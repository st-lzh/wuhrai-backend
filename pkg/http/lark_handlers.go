package http

import (
	"encoding/json"
	"net/http"

	"github.com/st-lzh/kubelet-wuhrai/pkg/lark"
	"k8s.io/klog/v2"
)

// HandleGetLarkConfig 获取飞书机器人配置（隐藏敏感字段）
func (s *Server) HandleGetLarkConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	w.Header().Set("Content-Type", "application/json")

	if s.larkClient == nil || s.agentConfig.LarkConfig == nil {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": true,
			"data": map[string]interface{}{
				"enabled": false,
				"message": "飞书机器人未配置",
			},
		})
		return
	}

	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"data": map[string]interface{}{
			"enabled": true,
			"config":  s.agentConfig.LarkConfig.MaskedConfig(),
		},
	})
}

// HandleUpdateLarkConfig 更新飞书机器人配置
func (s *Server) HandleUpdateLarkConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var newConfig lark.LarkConfig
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
	s.agentConfig.LarkConfig = &newConfig

	// 重新初始化飞书客户端
	if s.larkClient != nil {
		s.larkClient.Close()
	}

	larkClient, err := s.initLarkClient()
	if err != nil {
		klog.Errorf("🤖 [Lark] 重新初始化飞书客户端失败: %v", err)
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "重新初始化飞书客户端失败: " + err.Error(),
		})
		return
	}
	s.larkClient = larkClient

	klog.Infof("🤖 [Lark] 飞书配置已更新并重新初始化")

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"message": "飞书配置已更新",
		"data":    newConfig.MaskedConfig(),
	})
}
