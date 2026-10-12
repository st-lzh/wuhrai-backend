package http

import (
	"encoding/json"
	"net/http"

	"github.com/st-lzh/kubelet-wuhrai/pkg/scheduler"
	"k8s.io/klog/v2"
)

// HandleGetSchedulerConfig 获取调度器配置
func (s *Server) HandleGetSchedulerConfig(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if s.scheduler == nil {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": true,
			"data": map[string]interface{}{
				"enabled": false,
				"message": "调度器未初始化",
			},
		})
		return
	}

	status := s.scheduler.GetStatus()
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"data":    status,
	})
}

// HandleUpdateSchedulerConfig 更新调度器配置
func (s *Server) HandleUpdateSchedulerConfig(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	var config scheduler.SchedulerConfig
	if err := json.NewDecoder(r.Body).Decode(&config); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "无效的配置格式: " + err.Error(),
		})
		return
	}

	if s.scheduler == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "调度器未初始化，请先配置飞书机器人",
		})
		return
	}

	if err := s.scheduler.ReloadConfig(&config); err != nil {
		klog.Errorf("[Scheduler] 更新配置失败: %v", err)
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "更新调度器配置失败: " + err.Error(),
		})
		return
	}

	klog.Info("[Scheduler] 调度器配置已更新")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"message": "调度器配置已更新",
		"data":    config,
	})
}

// HandleTriggerDailyReport 手动触发早报
func (s *Server) HandleTriggerDailyReport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if s.scheduler == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "调度器未初始化",
		})
		return
	}

	// 异步执行，立即返回
	go func() {
		if err := s.scheduler.TriggerDailyReport(r.Context()); err != nil {
			klog.Errorf("[Scheduler] 手动触发早报失败: %v", err)
		}
	}()

	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"message": "早报生成已触发，结果将推送到飞书",
	})
}

// HandleTriggerAlertCheck 手动触发告警检查
func (s *Server) HandleTriggerAlertCheck(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if s.scheduler == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "调度器未初始化",
		})
		return
	}

	// 异步执行，立即返回
	go func() {
		if err := s.scheduler.TriggerAlertCheck(r.Context()); err != nil {
			klog.Errorf("[Scheduler] 手动触发告警检查失败: %v", err)
		}
	}()

	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"message": "告警检查已触发，异常结果将推送到飞书",
	})
}

// HandleGetSchedulerStatus 获取调度器运行状态
func (s *Server) HandleGetSchedulerStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if s.scheduler == nil {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": true,
			"data": map[string]interface{}{
				"running":   false,
				"message":   "调度器未初始化",
			},
		})
		return
	}

	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"data":    s.scheduler.GetStatus(),
	})
}
