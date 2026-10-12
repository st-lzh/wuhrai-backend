package weixin

import (
	"bytes"
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	qrterminal "github.com/mdp/qrterminal/v3"
	"github.com/st-lzh/kubelet-wuhrai/pkg/hosts"
	"k8s.io/klog/v2"
)

// QueryResult 查询执行结果（与 lark.QueryResult 对称）
type QueryResult struct {
	Success  bool   // 是否成功
	Data     string // 文本结果
	Error    string // 错误信息
	Server   string // 目标服务器
	ToolName string // 使用的工具名称
	Command  string // 执行的命令
}

// ChatApprovalFunc 基于聊天消息的审批回调类型
type ChatApprovalFunc func(ctx context.Context, command, toolName, riskLevel, riskDesc string) (bool, error)

// QueryFunc 查询执行函数类型（与 lark.QueryFunc 签名对称）
type QueryFunc func(ctx context.Context, query string, hostConfig *SSHHostConfig, chatApprovalFunc ChatApprovalFunc) (*QueryResult, error)

// pendingApproval 待审批请求
type pendingApproval struct {
	responseCh chan bool
	createdAt  time.Time
}

// Client 微信个人号机器人客户端（基于 iLink Bot API）
type Client struct {
	config           *WeixinConfig
	ilink            *ILinkClient
	dedupCache       *DedupCache
	queryFunc        QueryFunc
	hostInventory    *hosts.Inventory
	stopCh           chan struct{}
	pendingApprovals sync.Map // map[fromUserID]*pendingApproval
}

// NewClient 创建微信机器人客户端
func NewClient(config *WeixinConfig, queryFunc QueryFunc) (*Client, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}

	client := &Client{
		config:     config,
		ilink:      NewILinkClient(config.BotToken, config.ILinkBaseURL),
		dedupCache: NewDedupCache(5 * time.Minute),
		queryFunc:  queryFunc,
		stopCh:     make(chan struct{}),
	}

	klog.Infof("📱 [WeChat] 微信机器人客户端初始化成功 (hasToken=%v)", config.HasBotToken())
	return client, nil
}

// Start 启动长轮询 goroutine
func (c *Client) Start() {
	if !c.config.HasBotToken() {
		klog.Warning("📱 [WeChat] bot_token 未配置，长轮询未启动")
		// 自动获取 QR 二维码并在日志中展示
		go c.showQRCodeInLog()
		return
	}
	go c.pollLoop()
	klog.Info("📱 [WeChat] 长轮询已启动，等待微信消息...")
}

// showQRCodeInLog 自动获取 QR 二维码并在日志中展示，扫码成功后自动启动长轮询
func (c *Client) showQRCodeInLog() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	klog.Info("📱 [WeChat] 正在获取微信登录二维码...")

	// 重试3次获取二维码
	var qrResp *QRCodeResponse
	var err error
	for attempt := 1; attempt <= 3; attempt++ {
		qrResp, err = c.ilink.GetQRCode(ctx)
		if err == nil {
			break
		}
		klog.Warningf("📱 [WeChat] 获取二维码失败 (第%d/3次): %v", attempt, err)
		if attempt < 3 {
			klog.Infof("📱 [WeChat] %d秒后重试...", attempt*5)
			select {
			case <-time.After(time.Duration(attempt*5) * time.Second):
			case <-ctx.Done():
				err = ctx.Err()
				break
			case <-c.stopCh:
				return
			}
		}
	}

	if err != nil {
		klog.Errorf("📱 [WeChat] 3次重试均失败: %v", err)
		klog.Info("════════════════════════════════════════════")
		klog.Info("📱 [WeChat] 自动获取失败，请手动触发微信登录：")
		klog.Info("📱 [WeChat]   curl -s http://localhost:2081/api/weixin/qrcode | python3 -m json.tool")
		klog.Info("📱 [WeChat] 或从已登录的服务器复制 token：")
		klog.Info("📱 [WeChat]   scp 已登录服务器:/etc/kubelet-wuhrai/weixin_token.json /etc/kubelet-wuhrai/")
		klog.Info("📱 [WeChat]   systemctl restart kubelet-wuhrai")
		klog.Info("════════════════════════════════════════════")
		return
	}

	klog.Info("════════════════════════════════════════════")
	klog.Info("📱 [WeChat] 微信登录二维码已生成")
	klog.Info("════════════════════════════════════════════")
	klog.Infof("📱 [WeChat] 请用微信扫描以下二维码:")
	// 生成 ASCII 二维码输出到日志
	var qrBuf bytes.Buffer
	qrterminal.GenerateHalfBlock(qrResp.QRCodeImgContent, qrterminal.L, &qrBuf)
	for _, line := range strings.Split(qrBuf.String(), "\n") {
		if line != "" {
			klog.Infof("  %s", line)
		}
	}
	klog.Info("════════════════════════════════════════════")
	klog.Infof("📱 [WeChat] 链接: %s", qrResp.QRCodeImgContent)
	klog.Info("📱 [WeChat] 二维码有效期约 5 分钟，过期后重启服务可重新生成")
	klog.Info("════════════════════════════════════════════")

	// 轮询扫码状态
	for {
		select {
		case <-ctx.Done():
			klog.Warning("📱 [WeChat] 二维码已过期，请重启服务或调用 POST /api/weixin/qrcode 重新获取")
			return
		case <-c.stopCh:
			return
		case <-time.After(2 * time.Second):
		}

		statusResp, err := c.ilink.GetQRCodeStatus(ctx, qrResp.QRCode)
		if err != nil {
			klog.V(2).Infof("📱 [WeChat] 查询扫码状态失败: %v", err)
			continue
		}

		switch statusResp.Status {
		case "scanned":
			klog.Info("📱 [WeChat] 已扫码，请在手机上确认...")
		case "confirmed":
			if statusResp.BotToken == "" {
				klog.Error("📱 [WeChat] 扫码确认但未返回 bot_token")
				return
			}
			klog.Infof("📱 [WeChat] 扫码登录成功！")
			if err := c.config.SaveToken(statusResp.BotToken, "", statusResp.BaseURL); err != nil {
				klog.Errorf("📱 [WeChat] 保存 bot_token 失败: %v", err)
				return
			}
			c.ilink.SetBotToken(statusResp.BotToken)
			c.ilink.SetBaseURL(statusResp.BaseURL)
			klog.Info("📱 [WeChat] bot_token 已保存，启动长轮询...")
			go c.pollLoop()
			return
		case "expired":
			klog.Warning("📱 [WeChat] 二维码已过期，请重启服务或调用 POST /api/weixin/qrcode 重新获取")
			return
		}
	}
}

// Stop 停止长轮询
func (c *Client) Stop() {
	close(c.stopCh)
	c.dedupCache.Stop()
	klog.Info("📱 [WeChat] 微信机器人客户端已停止")
}

// SetHostInventory 设置主机清单（用于消息中的主机名解析）
func (c *Client) SetHostInventory(inv *hosts.Inventory) {
	c.hostInventory = inv
}

// GetILinkClient 返回 iLink 客户端（供 handler 调用 QR 登录）
func (c *Client) GetILinkClient() *ILinkClient {
	return c.ilink
}

// UpdateBotToken 更新 bot_token 和 base_url，并重启长轮询
func (c *Client) UpdateBotToken(botToken, botID, baseURL string) error {
	// 保存 token 和 baseURL 到文件
	if err := c.config.SaveToken(botToken, botID, baseURL); err != nil {
		return err
	}

	// 更新 iLink 客户端
	c.ilink.SetBotToken(botToken)
	c.ilink.SetBaseURL(baseURL)

	// 如果长轮询尚未运行，启动它
	klog.Infof("📱 [WeChat] bot_token 已更新 (baseURL=%s)，启动长轮询...", baseURL)
	go c.pollLoop()

	return nil
}

// --- 长轮询主循环 ---

func (c *Client) pollLoop() {
	cursor := ""
	retryDelay := time.Second

	for {
		select {
		case <-c.stopCh:
			klog.Info("📱 [WeChat] 长轮询已停止")
			return
		default:
		}

		ctx, cancel := context.WithTimeout(context.Background(), longPollTimeout+5*time.Second)
		resp, err := c.ilink.GetUpdates(ctx, cursor)
		cancel()

		if err != nil {
			klog.Errorf("📱 [WeChat] 长轮询失败: %v", err)
			// 指数退避重试，最大 30s
			select {
			case <-c.stopCh:
				return
			case <-time.After(retryDelay):
			}
			if retryDelay < 30*time.Second {
				retryDelay *= 2
			}
			continue
		}

		// 重置重试延迟
		retryDelay = time.Second

		// 更新游标
		if resp.GetUpdatesBuf != "" {
			cursor = resp.GetUpdatesBuf
		}

		klog.Infof("📱 [WeChat] 长轮询返回: msgs=%d, cursor_len=%d", len(resp.Msgs), len(cursor))

		// 处理收到的消息
		for _, msg := range resp.Msgs {
			// 只处理用户发来的消息（message_type=1）
			if msg.MessageType != 1 {
				continue
			}
			// 异步处理每条消息
			go c.processMessage(context.Background(), &msg)
		}
	}
}

// --- 消息处理 ---

func (c *Client) processMessage(ctx context.Context, msg *InboundMessage) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	// 提取文本
	text := msg.ExtractText()
	if strings.TrimSpace(text) == "" {
		klog.V(2).Info("📱 [WeChat] 收到非文本消息，忽略")
		c.replyText(ctx, msg, FormatUnsupportedMessage())
		return
	}

	klog.Infof("📱 [WeChat] 收到消息: from=%s, text=%s", msg.FromUserID, text)

	// 优先检查是否为审批响应
	if pa, ok := c.pendingApprovals.LoadAndDelete(msg.FromUserID); ok {
		approval := pa.(*pendingApproval)
		approved := isApprovalResponse(text)
		select {
		case approval.responseCh <- approved:
		default:
		}
		if approved {
			c.replyText(ctx, msg, "✅ 已确认，正在执行...")
		} else {
			c.replyText(ctx, msg, "❌ 已取消执行")
		}
		return
	}

	// 去重检查
	dedupKey := MessageKey(msg.FromUserID, text)
	if c.dedupCache.IsDuplicate(dedupKey) {
		klog.V(2).Infof("📱 [WeChat] 消息重复，跳过: from=%s", msg.FromUserID)
		return
	}

	// 权限检查
	if !c.config.IsUserAllowed(msg.FromUserID) {
		klog.Warningf("📱 [WeChat] 用户 %s 无权使用机器人", msg.FromUserID)
		c.replyText(ctx, msg, FormatPermissionDenied())
		return
	}

	// 发送 typing 状态
	c.ilink.SendTyping(ctx, msg.FromUserID, "")

	// 发送"处理中"提示
	c.replyText(ctx, msg, FormatProcessing(text))

	// 解析目标服务器
	hostConfig := c.resolveHostConfig(text)

	// 构建聊天审批回调
	approvalFunc := c.buildChatApprovalFunc(msg.FromUserID, msg.ContextToken)

	// 执行 AI 对话
	startTime := time.Now()
	result, err := c.queryFunc(ctx, text, hostConfig, approvalFunc)
	duration := time.Since(startTime)

	// 格式化并发送结果
	var replyText string
	if err != nil {
		klog.Errorf("📱 [WeChat] 查询执行失败: %v", err)
		replyText = FormatError("命令执行失败", err.Error())
	} else if result != nil && !result.Success {
		replyText = FormatError("命令执行失败", result.Error)
	} else if result != nil {
		replyText = FormatQueryResult(result, text, duration)
	} else {
		replyText = FormatError("未知错误", "未获取到执行结果")
	}

	if err := c.replyText(ctx, msg, replyText); err != nil {
		klog.Errorf("📱 [WeChat] 回复消息失败: %v", err)
	} else {
		klog.Infof("📱 [WeChat] 消息处理完成: from=%s, duration=%v", msg.FromUserID, duration)
	}
}

// replyText 回复文本消息（携带 context_token）
func (c *Client) replyText(ctx context.Context, originalMsg *InboundMessage, text string) error {
	return c.ilink.SendTextMessage(ctx, originalMsg.FromUserID, originalMsg.ContextToken, text)
}

// --- 主机解析 ---

var ipRegexp = regexp.MustCompile(`\b(\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3})\b`)

// resolveHostConfig 从消息文本中解析目标服务器
func (c *Client) resolveHostConfig(text string) *SSHHostConfig {
	// 1. 如果有主机清单，优先按名称/IP/标签匹配
	if c.hostInventory != nil {
		allHosts := c.hostInventory.AllHosts()

		// 按 IP 精确匹配
		matches := ipRegexp.FindStringSubmatch(text)
		if len(matches) > 1 {
			ip := matches[1]
			if entry := c.hostInventory.FindByIP(ip); entry != nil {
				klog.Infof("📱 [WeChat] 主机清单匹配(IP): %s → %s (%s)", ip, entry.Name, entry.IP)
				return hostEntryToSSHConfig(entry)
			}
		}

		// 按主机名模糊匹配
		textLower := strings.ToLower(text)
		for _, h := range allHosts {
			if strings.Contains(textLower, strings.ToLower(h.Name)) {
				klog.Infof("📱 [WeChat] 主机清单匹配(名称): %s → %s (%s)", h.Name, h.Name, h.IP)
				return hostEntryToSSHConfig(&h)
			}
		}

		// 按标签匹配
		for _, h := range allHosts {
			for _, v := range h.Labels {
				if strings.Contains(textLower, strings.ToLower(v)) {
					klog.Infof("📱 [WeChat] 主机清单匹配(标签): %s → %s (%s)", v, h.Name, h.IP)
					return hostEntryToSSHConfig(&h)
				}
			}
			if h.Description != "" && strings.Contains(textLower, strings.ToLower(h.Description)) {
				klog.Infof("📱 [WeChat] 主机清单匹配(描述): %s → %s (%s)", h.Description, h.Name, h.IP)
				return hostEntryToSSHConfig(&h)
			}
		}
	}

	// 2. 回退到 IP 解析
	matches := ipRegexp.FindStringSubmatch(text)
	if len(matches) > 1 {
		ip := matches[1]
		if c.config.DefaultHost != nil {
			return &SSHHostConfig{
				ID:       c.config.DefaultHost.ID,
				Name:     ip,
				IP:       ip,
				Port:     c.config.DefaultHost.Port,
				Username: c.config.DefaultHost.Username,
				Password: c.config.DefaultHost.Password,
				KeyPath:  c.config.DefaultHost.KeyPath,
				AuthType: c.config.DefaultHost.AuthType,
			}
		}
		return &SSHHostConfig{
			Name:     ip,
			IP:       ip,
			Port:     22,
			Username: "root",
			AuthType: "password",
		}
	}

	return c.config.DefaultHost
}

// hostEntryToSSHConfig 将主机清单条目转换为 SSHHostConfig
func hostEntryToSSHConfig(entry *hosts.HostEntry) *SSHHostConfig {
	return &SSHHostConfig{
		ID:       entry.Name,
		Name:     entry.Name,
		IP:       entry.IP,
		Port:     entry.Port,
		Username: entry.Username,
		Password: entry.Password,
		KeyPath:  entry.KeyPath,
		AuthType: entry.AuthType,
	}
}

// --- 聊天审批 ---

// buildChatApprovalFunc 为指定用户构建聊天审批回调
func (c *Client) buildChatApprovalFunc(fromUserID, contextToken string) ChatApprovalFunc {
	return func(ctx context.Context, command, toolName, riskLevel, riskDesc string) (bool, error) {
		// 发送审批请求消息
		approvalMsg := FormatApprovalRequest(command, toolName, riskLevel, riskDesc)
		if err := c.ilink.SendTextMessage(ctx, fromUserID, contextToken, approvalMsg); err != nil {
			return false, fmt.Errorf("发送审批请求失败: %w", err)
		}
		klog.Infof("📱 [WeChat] 已发送审批请求: user=%s, command=%s, risk=%s", fromUserID, command, riskLevel)

		// 创建等待通道
		responseCh := make(chan bool, 1)
		c.pendingApprovals.Store(fromUserID, &pendingApproval{
			responseCh: responseCh,
			createdAt:  time.Now(),
		})

		// 等待回复（2分钟超时）
		select {
		case approved := <-responseCh:
			return approved, nil
		case <-time.After(2 * time.Minute):
			c.pendingApprovals.Delete(fromUserID)
			// 通知用户超时
			c.ilink.SendTextMessage(ctx, fromUserID, contextToken, "⏰ 审批超时，命令已自动取消")
			return false, fmt.Errorf("审批超时（2分钟）")
		case <-ctx.Done():
			c.pendingApprovals.Delete(fromUserID)
			return false, ctx.Err()
		}
	}
}

// isApprovalResponse 判断消息是否为审批确认响应
func isApprovalResponse(text string) bool {
	t := strings.TrimSpace(strings.ToLower(text))
	approveWords := []string{"y", "yes", "是", "确认", "执行", "ok", "好", "同意", "批准"}
	for _, w := range approveWords {
		if t == w {
			return true
		}
	}
	return false
}
