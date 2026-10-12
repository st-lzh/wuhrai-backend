package http

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/gorilla/mux"
	"github.com/st-lzh/kubelet-wuhrai/pkg/scheduler"
	"k8s.io/klog/v2"
)

// HandleListCronTasks GET /api/cron/tasks — 列出所有自定义定时任务
func (s *Server) HandleListCronTasks(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if s.scheduler == nil {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": true,
			"data":    []interface{}{},
			"total":   0,
			"message": "调度器未初始化",
		})
		return
	}

	tasks := s.scheduler.GetCronTasks()
	if tasks == nil {
		tasks = []scheduler.CronTask{}
	}

	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"data":    tasks,
		"total":   len(tasks),
	})
}

// HandleCreateCronTask POST /api/cron/tasks — 创建自定义定时任务
func (s *Server) HandleCreateCronTask(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if s.scheduler == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "调度器未初始化",
		})
		return
	}

	var task scheduler.CronTask
	if err := json.NewDecoder(r.Body).Decode(&task); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "请求体解析失败: " + err.Error(),
		})
		return
	}

	if task.Name == "" || task.CronExpr == "" || task.Prompt == "" {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "name、cronExpr、prompt 为必填字段",
		})
		return
	}

	klog.Infof("[CronAPI] 创建定时任务: %s (cron=%s)", task.Name, task.CronExpr)

	if err := s.scheduler.AddTask(task); err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   err.Error(),
		})
		return
	}

	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"message": "任务创建成功",
		"data":    task,
	})
}

// HandleUpdateCronTask PUT /api/cron/tasks/{id} — 更新自定义定时任务
func (s *Server) HandleUpdateCronTask(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	vars := mux.Vars(r)
	id := vars["id"]

	if s.scheduler == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "调度器未初始化",
		})
		return
	}

	var task scheduler.CronTask
	if err := json.NewDecoder(r.Body).Decode(&task); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "请求体解析失败: " + err.Error(),
		})
		return
	}

	task.ID = id

	klog.Infof("[CronAPI] 更新定时任务: %s (id=%s)", task.Name, id)

	if err := s.scheduler.UpdateTask(task); err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   err.Error(),
		})
		return
	}

	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"message": "任务更新成功",
	})
}

// HandleDeleteCronTask DELETE /api/cron/tasks/{id} — 删除自定义定时任务
func (s *Server) HandleDeleteCronTask(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	vars := mux.Vars(r)
	id := vars["id"]

	if s.scheduler == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "调度器未初始化",
		})
		return
	}

	klog.Infof("[CronAPI] 删除定时任务: id=%s", id)

	if err := s.scheduler.RemoveTask(id); err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   err.Error(),
		})
		return
	}

	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"message": "任务删除成功",
	})
}

// HandleTriggerCronTask POST /api/cron/tasks/{id}/trigger — 手动触发定时任务
func (s *Server) HandleTriggerCronTask(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	vars := mux.Vars(r)
	id := vars["id"]

	if s.scheduler == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "调度器未初始化",
		})
		return
	}

	klog.Infof("[CronAPI] 手动触发定时任务: id=%s", id)

	if err := s.scheduler.TriggerTask(id); err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   err.Error(),
		})
		return
	}

	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"message": "任务已触发（异步执行中）",
	})
}

// HandleGetCronTaskHistory GET /api/cron/tasks/{id}/history — 获取任务执行历史
func (s *Server) HandleGetCronTaskHistory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	vars := mux.Vars(r)
	id := vars["id"]

	if s.scheduler == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "调度器未初始化",
		})
		return
	}

	limit := 20
	if limitStr := r.URL.Query().Get("limit"); limitStr != "" {
		if v, err := strconv.Atoi(limitStr); err == nil && v > 0 {
			limit = v
		}
	}

	history, err := s.scheduler.GetCronTaskHistory(id, limit)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   err.Error(),
		})
		return
	}

	if history == nil {
		history = []scheduler.CronTaskExecution{}
	}

	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"data":    history,
		"total":   len(history),
	})
}
