package weixin

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"k8s.io/klog/v2"
)

const (
	// ILinkBaseURL iLink Bot API 基地址
	ILinkBaseURL = "https://ilinkai.weixin.qq.com"

	// 长轮询超时（服务端 35s，客户端稍长）
	longPollTimeout = 40 * time.Second
	// 普通请求超时
	defaultTimeout = 15 * time.Second
)

// ILinkClient iLink Bot API HTTP 客户端
type ILinkClient struct {
	botToken   string
	baseURL    string       // API base URL（QR 登录时可能返回不同 URL）
	httpClient *http.Client
	pollClient *http.Client // 长轮询专用（超时更长）
}

// NewILinkClient 创建 iLink API 客户端
func NewILinkClient(botToken, baseURL string) *ILinkClient {
	if baseURL == "" {
		baseURL = ILinkBaseURL
	}
	return &ILinkClient{
		botToken: botToken,
		baseURL:  baseURL,
		httpClient: &http.Client{
			Timeout: defaultTimeout,
		},
		pollClient: &http.Client{
			Timeout: longPollTimeout,
		},
	}
}

// SetBotToken 更新 bot_token（QR 登录成功后调用）
func (c *ILinkClient) SetBotToken(token string) {
	c.botToken = token
}

// SetBaseURL 更新 API base URL
func (c *ILinkClient) SetBaseURL(baseURL string) {
	if baseURL != "" {
		c.baseURL = baseURL
	}
}

// --- 数据结构 ---

// QRCodeResponse 获取二维码响应（扁平格式）
type QRCodeResponse struct {
	Ret             int    `json:"ret"`
	ErrMsg          string `json:"err_msg,omitempty"`
	QRCode          string `json:"qrcode"`            // 二维码标识（用于轮询状态）
	QRCodeImgContent string `json:"qrcode_img_content"` // 二维码图片 URL
}

// QRCodeStatusResponse 二维码状态响应（扁平格式）
type QRCodeStatusResponse struct {
	Ret      int    `json:"ret"`
	ErrMsg   string `json:"err_msg,omitempty"`
	Status   string `json:"status"`    // "waiting" / "scanned" / "confirmed" / "expired"
	BotToken string `json:"bot_token"` // status=confirmed 时返回
	BaseURL  string `json:"baseurl"`   // 可选的自定义 base URL
}

// UpdatesResponse 长轮询消息响应
type UpdatesResponse struct {
	Ret           int              `json:"ret"`
	ErrMsg        string           `json:"err_msg,omitempty"`
	GetUpdatesBuf string           `json:"get_updates_buf"` // 下次轮询的游标
	Msgs          []InboundMessage `json:"msgs"`
}

// InboundMessage 收到的微信消息
type InboundMessage struct {
	FromUserID   string     `json:"from_user_id"`
	ToUserID     string     `json:"to_user_id"`
	MessageType  int        `json:"message_type"` // 1=用户发, 2=Bot发
	ContextToken string     `json:"context_token"`
	ItemList     []ItemData `json:"item_list"`
}

// ItemData 消息内容项
type ItemData struct {
	Type     int       `json:"type"` // 1=文本, 2=图片, 3=语音, 4=文件, 5=视频
	TextItem *TextItem `json:"text_item,omitempty"`
}

// TextItem 文本消息内容
type TextItem struct {
	Text string `json:"text"`
}

// sendMessageRequest sendmessage 的请求体（消息包在 msg 对象中，需包含 base_info）
type sendMessageRequest struct {
	Msg      sendMessageBody `json:"msg"`
	BaseInfo baseInfoField   `json:"base_info"`
}

// sendMessageBody 发送消息的内部结构
type sendMessageBody struct {
	FromUserID   string     `json:"from_user_id"`
	ToUserID     string     `json:"to_user_id"`
	ClientID     string     `json:"client_id"`     // 唯一消息 ID（官方 SDK 要求）
	MessageType  int        `json:"message_type"`  // 2=Bot发送
	MessageState int        `json:"message_state"` // 2=已发送
	ContextToken string     `json:"context_token"`
	ItemList     []ItemData `json:"item_list"`
}

// sendTypingRequest sendtyping 的请求体（需包含 base_info）
type sendTypingRequest struct {
	ILinkUserID   string        `json:"ilink_user_id"`
	TypingTicket  string        `json:"typing_ticket,omitempty"`
	Status        int           `json:"status"` // 1=typing, 2=cancel
	BaseInfo      baseInfoField `json:"base_info"`
}

// getUpdatesRequest getupdates 请求体
type getUpdatesRequest struct {
	GetUpdatesBuf string        `json:"get_updates_buf,omitempty"`
	BaseInfo      baseInfoField `json:"base_info"`
}

type baseInfoField struct {
	ChannelVersion string `json:"channel_version"`
}

// --- API 方法 ---

// GetQRCode 获取登录二维码（GET /ilink/bot/get_bot_qrcode?bot_type=3）
func (c *ILinkClient) GetQRCode(ctx context.Context) (*QRCodeResponse, error) {
	url := c.baseURL + "/ilink/bot/get_bot_qrcode?bot_type=3"
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("创建请求失败: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-WECHAT-UIN", generateWechatUIN())

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("获取二维码失败: %w", err)
	}
	defer resp.Body.Close()

	var result QRCodeResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("解析二维码响应失败: %w", err)
	}

	if result.Ret != 0 {
		return nil, fmt.Errorf("获取二维码失败: ret=%d, err_msg=%s", result.Ret, result.ErrMsg)
	}

	klog.Infof("📱 [WeChat] 二维码已获取: qrcode=%s", result.QRCode)
	return &result, nil
}

// GetQRCodeStatus 轮询二维码扫码状态（GET /ilink/bot/get_qrcode_status?qrcode=xxx）
func (c *ILinkClient) GetQRCodeStatus(ctx context.Context, qrcode string) (*QRCodeStatusResponse, error) {
	url := fmt.Sprintf("%s/ilink/bot/get_qrcode_status?qrcode=%s", c.baseURL, qrcode)
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("创建请求失败: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-WECHAT-UIN", generateWechatUIN())

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("查询扫码状态失败: %w", err)
	}
	defer resp.Body.Close()

	var result QRCodeStatusResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("解析扫码状态响应失败: %w", err)
	}

	klog.V(2).Infof("📱 [WeChat] 扫码状态: status=%s", result.Status)
	return &result, nil
}

// GetUpdates 长轮询获取新消息（POST /ilink/bot/getupdates）
func (c *ILinkClient) GetUpdates(ctx context.Context, cursor string) (*UpdatesResponse, error) {
	body := getUpdatesRequest{
		GetUpdatesBuf: cursor,
		BaseInfo: baseInfoField{
			ChannelVersion: "1.0.2",
		},
	}

	resp, err := c.doPost(ctx, "/ilink/bot/getupdates", body, true)
	if err != nil {
		return nil, fmt.Errorf("长轮询获取消息失败: %w", err)
	}
	defer resp.Body.Close()

	var result UpdatesResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("解析消息响应失败: %w", err)
	}

	if result.Ret != 0 {
		return nil, fmt.Errorf("长轮询错误: ret=%d, err_msg=%s", result.Ret, result.ErrMsg)
	}

	if len(result.Msgs) > 0 {
		klog.V(2).Infof("📱 [WeChat] 收到 %d 条新消息", len(result.Msgs))
	}

	return &result, nil
}

// SendMessage 发送消息（POST /ilink/bot/sendmessage）
func (c *ILinkClient) SendMessage(ctx context.Context, toUserID, contextToken string, items []ItemData) error {
	body := sendMessageRequest{
		Msg: sendMessageBody{
			FromUserID:   "", // 官方 SDK 要求传空字符串
			ToUserID:     toUserID,
			ClientID:     generateClientID(), // 唯一消息标识
			MessageType:  2,                  // Bot 发送
			MessageState: 2,                  // 已发送（FINISH）
			ContextToken: contextToken,
			ItemList:     items,
		},
		BaseInfo: baseInfoField{
			ChannelVersion: "1.0.2",
		},
	}

	// 调试日志：打印发送请求
	reqJSON, _ := json.Marshal(body)
	klog.Infof("📱 [WeChat] SendMessage 请求: to=%s, contextToken=%s, body=%s", toUserID, contextToken, string(reqJSON))

	resp, err := c.doPost(ctx, "/ilink/bot/sendmessage", body, false)
	if err != nil {
		return fmt.Errorf("发送消息失败: %w", err)
	}
	defer resp.Body.Close()

	var result struct {
		Ret    int    `json:"ret"`
		ErrMsg string `json:"err_msg,omitempty"`
	}

	// 读取原始响应以便调试
	respBody, _ := io.ReadAll(resp.Body)
	klog.Infof("📱 [WeChat] SendMessage 响应: %s", string(respBody))

	if err := json.Unmarshal(respBody, &result); err != nil {
		return fmt.Errorf("解析发送响应失败: %w", err)
	}

	if result.Ret != 0 {
		return fmt.Errorf("发送消息失败: ret=%d, err_msg=%s", result.Ret, result.ErrMsg)
	}

	return nil
}

// SendTyping 发送正在输入状态（POST /ilink/bot/sendtyping）
func (c *ILinkClient) SendTyping(ctx context.Context, toUserID, ticket string) error {
	body := sendTypingRequest{
		ILinkUserID:  toUserID,
		TypingTicket: ticket,
		Status:       1, // 1=typing
		BaseInfo: baseInfoField{
			ChannelVersion: "1.0.2",
		},
	}

	resp, err := c.doPost(ctx, "/ilink/bot/sendtyping", body, false)
	if err != nil {
		klog.V(2).Infof("📱 [WeChat] 发送 typing 状态失败（非致命）: %v", err)
		return nil // typing 失败不影响主流程
	}
	defer resp.Body.Close()

	return nil
}

// SendTextMessage 发送纯文本消息（便捷方法）
func (c *ILinkClient) SendTextMessage(ctx context.Context, toUserID, contextToken, text string) error {
	items := []ItemData{
		{
			Type:     1,
			TextItem: &TextItem{Text: text},
		},
	}
	return c.SendMessage(ctx, toUserID, contextToken, items)
}

// --- 内部方法 ---

// doPost 发送 POST 请求（自动添加鉴权头）
func (c *ILinkClient) doPost(ctx context.Context, path string, body interface{}, longPoll bool) (*http.Response, error) {
	var bodyReader io.Reader
	if body != nil {
		jsonBytes, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("序列化请求体失败: %w", err)
		}
		bodyReader = bytes.NewReader(jsonBytes)
	}

	url := c.baseURL + path
	req, err := http.NewRequestWithContext(ctx, "POST", url, bodyReader)
	if err != nil {
		return nil, fmt.Errorf("创建请求失败: %w", err)
	}

	// 设置请求头
	req.Header.Set("Content-Type", "application/json")
	if c.botToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.botToken)
		req.Header.Set("AuthorizationType", "ilink_bot_token")
	}
	// X-WECHAT-UIN 防重放头
	req.Header.Set("X-WECHAT-UIN", generateWechatUIN())

	// 选择 HTTP 客户端
	client := c.httpClient
	if longPoll {
		client = c.pollClient
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(respBody))
	}

	return resp, nil
}

// generateWechatUIN 生成 X-WECHAT-UIN 头（base64(string(randomUint32))）
func generateWechatUIN() string {
	var n uint32
	if err := binary.Read(rand.Reader, binary.LittleEndian, &n); err != nil {
		// fallback: 使用时间戳
		n = uint32(time.Now().UnixNano() & 0xFFFFFFFF)
	}
	s := fmt.Sprintf("%d", n)
	return base64.StdEncoding.EncodeToString([]byte(s))
}

// generateClientID 生成唯一消息 ID（与官方 SDK generateId 对齐）
func generateClientID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("wuhrai-%d", time.Now().UnixNano())
	}
	return fmt.Sprintf("wuhrai-%x", b)
}

// ExtractText 从 InboundMessage 中提取纯文本
func (m *InboundMessage) ExtractText() string {
	for _, item := range m.ItemList {
		if item.Type == 1 && item.TextItem != nil {
			return item.TextItem.Text
		}
	}
	return ""
}
