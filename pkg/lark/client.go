package lark

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/core/httpserverext"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	lark "github.com/larksuite/oapi-sdk-go/v3"
	"github.com/st-lzh/kubelet-wuhrai/pkg/hosts"
	"k8s.io/klog/v2"
)

// QueryResult 查询执行结果
type QueryResult struct {
	Success  bool   // 是否成功
	Data     string // 文本结果
	Error    string // 错误信息
	Server   string // 目标服务器
	ToolName string // 使用的工具名称
	Command  string // 执行的命令
}

// QueryFunc 查询执行函数类型
// 由 http.Server 注入，封装 createConversation + Init + RunOneRound 流程
type QueryFunc func(ctx context.Context, query string, hostConfig *SSHHostConfig) (*QueryResult, error)

// Client 飞书机器人客户端
type Client struct {
	config        *LarkConfig
	larkClient    *lark.Client
	dedupCache    *DedupCache
	queryFunc     QueryFunc
	hostInventory *hosts.Inventory // 主机清单（可选）
}

// NewClient 创建飞书机器人客户端
func NewClient(config *LarkConfig, queryFunc QueryFunc) (*Client, error) {
	if err := config.Validate(); err != nil {
		return nil, fmt.Errorf("飞书配置验证失败: %w", err)
	}

	// 创建飞书 SDK 客户端
	larkClient := lark.NewClient(config.AppID, config.AppSecret)

	client := &Client{
		config:     config,
		larkClient: larkClient,
		dedupCache: NewDedupCache(5 * time.Minute),
		queryFunc:  queryFunc,
	}

	klog.Infof("🤖 [Lark] 飞书机器人客户端初始化成功: AppID=%s", config.AppID)
	return client, nil
}

// GetEventHandler 返回飞书事件处理 HTTP Handler
func (c *Client) GetEventHandler() http.Handler {
	// 创建事件分发器
	handler := dispatcher.NewEventDispatcher(c.config.VerificationToken, c.config.EncryptKey)

	// 注册消息接收事件处理器
	handler.OnP2MessageReceiveV1(func(ctx context.Context, event *larkim.P2MessageReceiveV1) error {
		// 异步处理消息，立即返回 ACK
		go c.handleMessageAsync(event)
		return nil
	})

	return http.HandlerFunc(httpserverext.NewEventHandlerFunc(handler))
}

// handleMessageAsync 异步处理飞书消息
func (c *Client) handleMessageAsync(event *larkim.P2MessageReceiveV1) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	if err := c.processMessage(ctx, event); err != nil {
		klog.Errorf("🤖 [Lark] 消息处理失败: %v", err)
	}
}

// processMessage 处理飞书消息
func (c *Client) processMessage(ctx context.Context, event *larkim.P2MessageReceiveV1) error {
	msg := event.Event.Message
	sender := event.Event.Sender

	// 获取消息 ID 用于去重
	msgID := *msg.MessageId
	if c.dedupCache.IsDuplicate(msgID) {
		klog.V(2).Infof("🤖 [Lark] 消息重复，跳过: %s", msgID)
		return nil
	}

	// 获取发送者信息
	senderID := ""
	if sender != nil && sender.SenderId != nil && sender.SenderId.OpenId != nil {
		senderID = *sender.SenderId.OpenId
	}

	// 检查用户权限
	if !c.config.IsUserAllowed(senderID) {
		klog.Warningf("🤖 [Lark] 用户 %s 无权使用机器人", senderID)
		return c.replyCard(ctx, msgID, BuildErrorCard("权限不足", "您没有使用此机器人的权限，请联系管理员。"))
	}

	// 提取消息文本
	text, err := extractMessageText(msg)
	if err != nil {
		klog.Errorf("🤖 [Lark] 提取消息文本失败: %v", err)
		return err
	}

	if strings.TrimSpace(text) == "" {
		return c.replyCard(ctx, msgID, BuildErrorCard("无法处理", "请发送文本消息。"))
	}

	klog.Infof("🤖 [Lark] 收到消息: msgID=%s, sender=%s, text=%s", msgID, senderID, text)

	// 发送"处理中"提示
	c.replyCard(ctx, msgID, BuildProcessingCard(text))

	// 解析目标服务器 IP（优先从主机清单查找）
	hostConfig := c.resolveHostConfigWithInventory(text)

	// 执行 LLM + Skill 对话
	startTime := time.Now()
	result, err := c.queryFunc(ctx, text, hostConfig)
	duration := time.Since(startTime)

	// 构建回复卡片
	var cardJSON string
	if err != nil {
		klog.Errorf("🤖 [Lark] 查询执行失败: %v", err)
		cardJSON = BuildErrorCard("命令执行失败", err.Error())
	} else if result != nil && !result.Success {
		cardJSON = BuildErrorCard("命令执行失败", result.Error)
	} else if result != nil {
		card := &CardMessage{
			Title:    "命令执行成功",
			Status:   "success",
			Server:   result.Server,
			Command:  result.Command,
			Output:   result.Data,
			Duration: formatDuration(duration),
			ToolName: result.ToolName,
			Query:    text,
		}
		cardJSON = card.BuildCard()
	} else {
		cardJSON = BuildErrorCard("未知错误", "未获取到执行结果")
	}

	// 发送结果卡片（使用新消息回复，而非更新处理中卡片）
	chatID := ""
	if msg.ChatId != nil {
		chatID = *msg.ChatId
	}
	return c.SendCardToChat(ctx, chatID, msgID, cardJSON)
}

// replyCard 回复飞书卡片消息（reply to message）
func (c *Client) replyCard(ctx context.Context, messageID string, cardJSON string) error {
	req := larkim.NewReplyMessageReqBuilder().
		MessageId(messageID).
		Body(larkim.NewReplyMessageReqBodyBuilder().
			MsgType("interactive").
			Content(cardJSON).
			Build()).
		Build()

	resp, err := c.larkClient.Im.Message.Reply(ctx, req)
	if err != nil {
		klog.Errorf("🤖 [Lark] 回复消息失败: %v", err)
		return err
	}

	if !resp.Success() {
		klog.Errorf("🤖 [Lark] 回复消息失败: code=%d, msg=%s", resp.Code, resp.Msg)
		return fmt.Errorf("lark reply error: code=%d, msg=%s", resp.Code, resp.Msg)
	}

	return nil
}

// SendCardToChat 发送卡片到群聊/私聊
func (c *Client) SendCardToChat(ctx context.Context, chatID, replyMsgID, cardJSON string) error {
	// 优先使用 reply（回复原消息）
	if replyMsgID != "" {
		return c.replyCard(ctx, replyMsgID, cardJSON)
	}

	// 如果没有 replyMsgID 但有 chatID，直接发送到聊天
	if chatID != "" {
		req := larkim.NewCreateMessageReqBuilder().
			ReceiveIdType("chat_id").
			Body(larkim.NewCreateMessageReqBodyBuilder().
				MsgType("interactive").
				ReceiveId(chatID).
				Content(cardJSON).
				Build()).
			Build()

		resp, err := c.larkClient.Im.Message.Create(ctx, req)
		if err != nil {
			return fmt.Errorf("发送消息到群聊失败: %w", err)
		}
		if !resp.Success() {
			return fmt.Errorf("发送消息到群聊失败: code=%d, msg=%s", resp.Code, resp.Msg)
		}
		return nil
	}

	return fmt.Errorf("无法发送消息：缺少 chatID 和 replyMsgID")
}

// SendTextMessage 发送纯文本消息（降级方案）
func (c *Client) SendTextMessage(ctx context.Context, chatID string, text string) error {
	content, _ := json.Marshal(map[string]string{"text": text})

	req := larkim.NewCreateMessageReqBuilder().
		ReceiveIdType("chat_id").
		Body(larkim.NewCreateMessageReqBodyBuilder().
			MsgType("text").
			ReceiveId(chatID).
			Content(string(content)).
			Build()).
		Build()

	resp, err := c.larkClient.Im.Message.Create(ctx, req)
	if err != nil {
		return fmt.Errorf("发送文本消息失败: %w", err)
	}
	if !resp.Success() {
		return fmt.Errorf("发送文本消息失败: code=%d, msg=%s", resp.Code, resp.Msg)
	}
	return nil
}

// Close 关闭客户端
func (c *Client) Close() {
	c.dedupCache.Stop()
	klog.Info("🤖 [Lark] 飞书机器人客户端已关闭")
}

// SetHostInventory 设置主机清单（用于消息中的主机名解析）
func (c *Client) SetHostInventory(inv *hosts.Inventory) {
	c.hostInventory = inv
}

// --- 辅助函数 ---

// extractMessageText 从飞书消息中提取纯文本
func extractMessageText(msg *larkim.EventMessage) (string, error) {
	if msg == nil || msg.Content == nil {
		return "", fmt.Errorf("消息为空")
	}

	msgType := ""
	if msg.MessageType != nil {
		msgType = *msg.MessageType
	}

	content := *msg.Content

	switch msgType {
	case "text":
		// 纯文本消息: {"text": "xxx"}
		var textMsg struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal([]byte(content), &textMsg); err != nil {
			return "", fmt.Errorf("解析文本消息失败: %w", err)
		}
		// 去掉 @机器人 的标记
		text := removeAtMention(textMsg.Text)
		return strings.TrimSpace(text), nil

	default:
		// 其他类型暂不支持，尝试提取文本
		var genericMsg struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal([]byte(content), &genericMsg); err == nil && genericMsg.Text != "" {
			return strings.TrimSpace(removeAtMention(genericMsg.Text)), nil
		}
		return "", fmt.Errorf("暂不支持的消息类型: %s", msgType)
	}
}

// removeAtMention 移除 @机器人 的标记
func removeAtMention(text string) string {
	// 飞书 @提及 格式: @_user_1 或类似
	re := regexp.MustCompile(`@_user_\d+\s*`)
	text = re.ReplaceAllString(text, "")
	// 也可能是 @机器人名称
	re2 := regexp.MustCompile(`@\S+\s*`)
	// 只在开头匹配 @ 标记
	if strings.HasPrefix(strings.TrimSpace(text), "@") {
		text = re2.ReplaceAllString(text, "")
	}
	return strings.TrimSpace(text)
}

// ipRegexp 匹配 IPv4 地址
var ipRegexp = regexp.MustCompile(`\b(\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3})\b`)

// resolveHostConfig 从消息文本中解析目标服务器
func resolveHostConfig(text string, defaultHost *SSHHostConfig) *SSHHostConfig {
	// 尝试从文本中提取 IP 地址
	matches := ipRegexp.FindStringSubmatch(text)
	if len(matches) > 1 {
		ip := matches[1]
		if defaultHost != nil {
			// 使用默认主机配置的认证信息，但替换 IP
			return &SSHHostConfig{
				ID:       defaultHost.ID,
				Name:     ip,
				IP:       ip,
				Port:     defaultHost.Port,
				Username: defaultHost.Username,
				Password: defaultHost.Password,
				KeyPath:  defaultHost.KeyPath,
				AuthType: defaultHost.AuthType,
			}
		}
		// 只有 IP，没有认证信息
		return &SSHHostConfig{
			Name:     ip,
			IP:       ip,
			Port:     22,
			Username: "root",
			AuthType: "password",
		}
	}

	// 没有找到 IP，使用默认主机
	return defaultHost
}

// resolveHostConfigWithInventory 增强版主机解析（优先从主机清单查找）
func (c *Client) resolveHostConfigWithInventory(text string) *SSHHostConfig {
	// 1. 如果有主机清单，先尝试按名称/IP/标签匹配
	if c.hostInventory != nil {
		allHosts := c.hostInventory.AllHosts()

		// 按 IP 精确匹配
		matches := ipRegexp.FindStringSubmatch(text)
		if len(matches) > 1 {
			ip := matches[1]
			if entry := c.hostInventory.FindByIP(ip); entry != nil {
				klog.Infof("🤖 [Lark] 主机清单匹配(IP): %s → %s (%s)", ip, entry.Name, entry.IP)
				return hostEntryToSSHConfig(entry)
			}
		}

		// 按主机名模糊匹配
		textLower := strings.ToLower(text)
		for _, h := range allHosts {
			if strings.Contains(textLower, strings.ToLower(h.Name)) {
				klog.Infof("🤖 [Lark] 主机清单匹配(名称): %s → %s (%s)", h.Name, h.Name, h.IP)
				return hostEntryToSSHConfig(&h)
			}
		}

		// 按标签匹配（如 "web服务器"、"数据库"）
		for _, h := range allHosts {
			for _, v := range h.Labels {
				if strings.Contains(textLower, strings.ToLower(v)) {
					klog.Infof("🤖 [Lark] 主机清单匹配(标签): %s → %s (%s)", v, h.Name, h.IP)
					return hostEntryToSSHConfig(&h)
				}
			}
			// 按描述匹配
			if h.Description != "" && strings.Contains(textLower, strings.ToLower(h.Description)) {
				klog.Infof("🤖 [Lark] 主机清单匹配(描述): %s → %s (%s)", h.Description, h.Name, h.IP)
				return hostEntryToSSHConfig(&h)
			}
		}
	}

	// 2. 回退到原始 IP 解析逻辑
	return resolveHostConfig(text, c.config.DefaultHost)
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

// formatDuration 格式化执行时间
func formatDuration(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return fmt.Sprintf("%.1fmin", d.Minutes())
}
