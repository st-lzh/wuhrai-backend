package http

import (
	"encoding/json"
	"net/http"

	"github.com/st-lzh/kubelet-wuhrai/pkg/weixin"
	"k8s.io/klog/v2"
)

// HandleGetWeixinConfig 获取微信机器人配置（隐藏敏感字段）
func (s *Server) HandleGetWeixinConfig(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if s.weixinClient == nil || s.agentConfig.WeixinConfig == nil {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": true,
			"data": map[string]interface{}{
				"enabled": false,
				"message": "微信机器人未配置",
			},
		})
		return
	}

	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"data": map[string]interface{}{
			"enabled": true,
			"config":  s.agentConfig.WeixinConfig.MaskedConfig(),
		},
	})
}

// HandleUpdateWeixinConfig 更新微信机器人配置
func (s *Server) HandleUpdateWeixinConfig(w http.ResponseWriter, r *http.Request) {
	var newConfig weixin.WeixinConfig
	if err := json.NewDecoder(r.Body).Decode(&newConfig); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "无效的配置格式: " + err.Error(),
		})
		return
	}

	if err := newConfig.Validate(); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   err.Error(),
		})
		return
	}

	// 更新配置
	s.agentConfig.WeixinConfig = &newConfig

	// 重新初始化微信客户端
	if s.weixinClient != nil {
		s.weixinClient.Stop()
	}

	wxClient, err := s.initWeixinClient()
	if err != nil {
		klog.Errorf("📱 [WeChat] 重新初始化微信客户端失败: %v", err)
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "重新初始化微信客户端失败: " + err.Error(),
		})
		return
	}
	s.weixinClient = wxClient
	wxClient.Start()

	klog.Infof("📱 [WeChat] 微信配置已更新并重新初始化")

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"message": "微信配置已更新",
		"data":    newConfig.MaskedConfig(),
	})
}

// HandleWeixinQRCode 触发微信 QR 登录流程，返回二维码
func (s *Server) HandleWeixinQRCode(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if s.weixinClient == nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "微信机器人未配置",
		})
		return
	}

	ilink := s.weixinClient.GetILinkClient()
	result, err := ilink.GetQRCode(r.Context())
	if err != nil {
		klog.Errorf("📱 [WeChat] 获取二维码失败: %v", err)
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "获取二维码失败: " + err.Error(),
		})
		return
	}

	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"data": map[string]interface{}{
			"qrcode":    result.QRCode,
			"qrcodeUrl": result.QRCodeImgContent,
		},
	})
}

// HandleWeixinQRCodeStatus 轮询 QR 扫码状态
func (s *Server) HandleWeixinQRCodeStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if s.weixinClient == nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "微信机器人未配置",
		})
		return
	}

	qrcode := r.URL.Query().Get("qrcode")
	if qrcode == "" {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "qrcode 参数不能为空",
		})
		return
	}

	ilink := s.weixinClient.GetILinkClient()
	result, err := ilink.GetQRCodeStatus(r.Context(), qrcode)
	if err != nil {
		klog.Errorf("📱 [WeChat] 查询扫码状态失败: %v", err)
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "查询扫码状态失败: " + err.Error(),
		})
		return
	}

	resp := map[string]interface{}{
		"success": true,
		"data": map[string]interface{}{
			"status": result.Status,
		},
	}

	// 登录成功（status="confirmed"），保存 token 并启动长轮询
	if result.Status == "confirmed" && result.BotToken != "" {
		klog.Infof("📱 [WeChat] QR 登录确认: botToken=%s..., baseURL=%s", result.BotToken[:min(8, len(result.BotToken))], result.BaseURL)
		if err := s.weixinClient.UpdateBotToken(result.BotToken, "", result.BaseURL); err != nil {
			klog.Errorf("📱 [WeChat] 保存 bot_token 失败: %v", err)
		} else {
			klog.Infof("📱 [WeChat] QR 登录成功，bot_token 已保存 (baseURL=%s)", result.BaseURL)
		}
		resp["data"].(map[string]interface{})["message"] = "登录成功，微信机器人已启动"
	}

	json.NewEncoder(w).Encode(resp)
}
