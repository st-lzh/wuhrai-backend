package scheduler

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/robfig/cron/v3"
	"github.com/st-lzh/kubelet-wuhrai/pkg/lark"
	"github.com/st-lzh/kubelet-wuhrai/pkg/ssh"
	"k8s.io/klog/v2"
)

// Scheduler 定时调度器
type Scheduler struct {
	cron         *cron.Cron
	config       *SchedulerConfig
	collector    *Collector
	dailyReport  *DailyReporter
	alertMonitor *AlertMonitor
	larkClient   *lark.Client
	hosts        []*ssh.HostConfig
	mu           sync.RWMutex
	running      bool
	// 通用定时任务支持
	taskStore    *TaskStore
	cronEntryMap map[string]cron.EntryID // taskID -> cron entryID
	queryFunc    lark.QueryFunc
}

// NewScheduler 创建调度器
func NewScheduler(larkClient *lark.Client, sshPool *ssh.Pool, queryFunc lark.QueryFunc) *Scheduler {
	collector := NewCollector(sshPool)

	cooldownTTL := 30 * time.Minute

	return &Scheduler{
		collector:    collector,
		dailyReport:  NewDailyReporter(collector, queryFunc, larkClient),
		alertMonitor: NewAlertMonitor(collector, queryFunc, larkClient, cooldownTTL),
		larkClient:   larkClient,
		queryFunc:    queryFunc,
		cronEntryMap: make(map[string]cron.EntryID),
	}
}

// Start 启动调度器
func (s *Scheduler) Start(config *SchedulerConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.running {
		return fmt.Errorf("调度器已在运行")
	}

	if config == nil || !config.Enabled {
		klog.Info("[Scheduler] 调度器未启用")
		return nil
	}

	s.config = config
	s.hosts = s.resolveHosts(config)

	// 更新 cooldown TTL
	if config.CooldownMinutes > 0 {
		s.alertMonitor.cooldownTTL = time.Duration(config.CooldownMinutes) * time.Minute
	}

	// 创建 cron 调度器
	s.cron = cron.New(cron.WithSeconds())

	if err := s.registerJobs(config); err != nil {
		return fmt.Errorf("注册定时任务失败: %w", err)
	}

	s.cron.Start()
	s.running = true

	klog.Infof("[Scheduler] 调度器已启动，监控 %d 台服务器", len(s.hosts))
	if config.DailyReportEnabled {
		klog.Infof("[Scheduler] 早报已启用: cron=%s", config.DailyReportCron)
	}
	if config.AlertMonitorEnabled {
		klog.Infof("[Scheduler] 告警监控已启用: cron=%s", config.AlertMonitorCron)
	}

	return nil
}

// Stop 停止调度器
func (s *Scheduler) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.cron != nil {
		ctx := s.cron.Stop()
		<-ctx.Done()
		s.cron = nil
	}
	s.running = false
	klog.Info("[Scheduler] 调度器已停止")
}

// ReloadConfig 重新加载配置（热更新）
func (s *Scheduler) ReloadConfig(config *SchedulerConfig) error {
	klog.Info("[Scheduler] 正在重新加载配置...")

	s.Stop()

	if config == nil || !config.Enabled {
		klog.Info("[Scheduler] 新配置未启用调度器")
		return nil
	}

	return s.Start(config)
}

// TriggerDailyReport 手动触发早报
func (s *Scheduler) TriggerDailyReport(ctx context.Context) error {
	s.mu.RLock()
	config := s.config
	hosts := s.hosts
	s.mu.RUnlock()

	if config == nil {
		config = DefaultSchedulerConfig()
	}

	if len(hosts) == 0 {
		return fmt.Errorf("没有配置监控主机")
	}

	return s.dailyReport.Run(ctx, config, hosts)
}

// TriggerAlertCheck 手动触发告警检查
func (s *Scheduler) TriggerAlertCheck(ctx context.Context) error {
	s.mu.RLock()
	config := s.config
	hosts := s.hosts
	s.mu.RUnlock()

	if config == nil {
		config = DefaultSchedulerConfig()
	}

	if len(hosts) == 0 {
		return fmt.Errorf("没有配置监控主机")
	}

	return s.alertMonitor.Run(ctx, config, hosts)
}

// GetStatus 获取调度器运行状态
func (s *Scheduler) GetStatus() map[string]interface{} {
	s.mu.RLock()
	defer s.mu.RUnlock()

	status := map[string]interface{}{
		"running":    s.running,
		"hostCount":  len(s.hosts),
	}

	if s.config != nil {
		status["config"] = s.config
	}

	if s.cron != nil {
		entries := s.cron.Entries()
		jobs := make([]map[string]interface{}, 0, len(entries))
		for _, entry := range entries {
			jobs = append(jobs, map[string]interface{}{
				"id":       entry.ID,
				"next":     entry.Next.Format(time.RFC3339),
				"prev":     entry.Prev.Format(time.RFC3339),
			})
		}
		status["jobs"] = jobs
	}

	return status
}

// UpdateHosts 更新监控主机列表
func (s *Scheduler) UpdateHosts(hosts []*ssh.HostConfig) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hosts = hosts
	klog.Infof("[Scheduler] 监控主机列表已更新: %d 台", len(hosts))
}

// registerJobs 注册定时任务
func (s *Scheduler) registerJobs(config *SchedulerConfig) error {
	if config.DailyReportEnabled && config.DailyReportCron != "" {
		cronExpr := ensureCronWithSeconds(config.DailyReportCron)
		_, err := s.cron.AddFunc(cronExpr, func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			defer cancel()

			s.mu.RLock()
			cfg := s.config
			hosts := s.hosts
			s.mu.RUnlock()

			if err := s.dailyReport.Run(ctx, cfg, hosts); err != nil {
				klog.Errorf("[Scheduler] 早报执行失败: %v", err)
			}
		})
		if err != nil {
			return fmt.Errorf("注册早报定时任务失败 (cron=%s): %w", cronExpr, err)
		}
	}

	if config.AlertMonitorEnabled && config.AlertMonitorCron != "" {
		cronExpr := ensureCronWithSeconds(config.AlertMonitorCron)
		_, err := s.cron.AddFunc(cronExpr, func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()

			s.mu.RLock()
			cfg := s.config
			hosts := s.hosts
			s.mu.RUnlock()

			if err := s.alertMonitor.Run(ctx, cfg, hosts); err != nil {
				klog.Errorf("[Scheduler] 告警检查执行失败: %v", err)
			}
		})
		if err != nil {
			return fmt.Errorf("注册告警监控定时任务失败 (cron=%s): %w", cronExpr, err)
		}
	}

	// 注册自定义 CronTask
	if s.taskStore != nil {
		for _, task := range s.taskStore.GetTasks() {
			if !task.Enabled {
				continue
			}
			if err := s.registerCronTask(task); err != nil {
				klog.Warningf("[Scheduler] 注册自定义任务失败 %s: %v", task.Name, err)
			}
		}
	}

	return nil
}

// resolveHosts 从配置中解析监控主机列表
func (s *Scheduler) resolveHosts(config *SchedulerConfig) []*ssh.HostConfig {
	var hosts []*ssh.HostConfig

	// 优先使用调度器配置中的主机列表
	for _, h := range config.Hosts {
		hosts = append(hosts, h.ToSSHHostConfig())
	}

	return hosts
}

// ensureCronWithSeconds 确保 cron 表达式包含秒字段
// robfig/cron/v3 使用 WithSeconds 选项时需要 6 字段
// 如果用户输入 5 字段的标准 cron，自动补上 "0" 秒
func ensureCronWithSeconds(expr string) string {
	fields := splitCronFields(expr)
	if len(fields) == 5 {
		return "0 " + expr
	}
	return expr
}

// splitCronFields 拆分 cron 表达式字段
func splitCronFields(expr string) []string {
	var fields []string
	inField := false
	start := 0
	for i, c := range expr {
		if c == ' ' || c == '\t' {
			if inField {
				fields = append(fields, expr[start:i])
				inField = false
			}
		} else {
			if !inField {
				start = i
				inField = true
			}
		}
	}
	if inField {
		fields = append(fields, expr[start:])
	}
	return fields
}

// ==================== 通用 CronTask 支持 ====================

// LoadCronTasks 从文件加载自定义定时任务
func (s *Scheduler) LoadCronTasks(cronFilePath string) error {
	store := NewTaskStore(cronFilePath)
	tasks, err := store.LoadTasks()
	if err != nil {
		return err
	}
	s.taskStore = store
	klog.Infof("[Scheduler] 已加载 %d 个自定义定时任务", len(tasks))
	return nil
}

// registerCronTask 注册单个自定义任务到 cron
func (s *Scheduler) registerCronTask(task CronTask) error {
	cronExpr := ensureCronWithSeconds(task.CronExpr)
	taskCopy := task
	entryID, err := s.cron.AddFunc(cronExpr, func() {
		s.executeCronTask(taskCopy)
	})
	if err != nil {
		return fmt.Errorf("注册 cron 表达式失败 (%s): %w", cronExpr, err)
	}
	s.cronEntryMap[task.ID] = entryID
	klog.Infof("[Scheduler] 已注册自定义任务: %s (cron=%s)", task.Name, task.CronExpr)
	return nil
}

// executeCronTask 执行自定义定时任务
func (s *Scheduler) executeCronTask(task CronTask) {
	timeout := time.Duration(task.Timeout) * time.Second
	if timeout == 0 {
		timeout = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	exec := CronTaskExecution{
		ID:        uuid.New().String(),
		TaskID:    task.ID,
		TaskName:  task.Name,
		Status:    "running",
		StartTime: time.Now().Format(time.RFC3339),
	}

	klog.Infof("[Scheduler] 执行自定义任务: %s (prompt=%s)", task.Name, truncateStr(task.Prompt, 80))

	// 解析 hostFilter 获取目标主机
	var hostConfig *lark.SSHHostConfig
	if task.HostFilter != "" {
		hostConfig = s.resolveHostFilter(task.HostFilter)
	}

	// 通过 queryFunc 执行（复用 LLM + 对话 + 工具链）
	var lastErr error
	maxRetries := task.Retries + 1
	if maxRetries < 1 {
		maxRetries = 1
	}

	for attempt := 1; attempt <= maxRetries; attempt++ {
		result, err := s.queryFunc(ctx, task.Prompt, hostConfig)
		if err == nil && result != nil && result.Success {
			exec.Status = "success"
			exec.Result = result.Data
			exec.EndTime = time.Now().Format(time.RFC3339)
			lastErr = nil
			break
		}
		if err != nil {
			lastErr = err
		} else if result != nil && result.Error != "" {
			lastErr = fmt.Errorf("%s", result.Error)
		} else {
			lastErr = fmt.Errorf("unknown error")
		}
		if attempt < maxRetries {
			klog.Warningf("[Scheduler] 任务 %s 第 %d 次执行失败，准备重试: %v", task.Name, attempt, lastErr)
			time.Sleep(time.Duration(attempt) * 5 * time.Second) // 简单退避
		}
	}

	if exec.Status != "success" {
		exec.Status = "failed"
		exec.EndTime = time.Now().Format(time.RFC3339)
		if lastErr != nil {
			exec.Error = lastErr.Error()
		}
		klog.Errorf("[Scheduler] 自定义任务执行失败: %s, error=%v", task.Name, lastErr)
	} else {
		klog.Infof("[Scheduler] 自定义任务执行成功: %s", task.Name)
	}

	// 持久化执行记录
	if s.taskStore != nil {
		s.taskStore.AppendExecution(exec)
	}

	// 飞书推送结果
	chatID := task.NotifyChat
	if chatID == "" {
		s.mu.RLock()
		if s.config != nil {
			chatID = s.config.TargetChatID
		}
		s.mu.RUnlock()
	}
	if chatID != "" && s.larkClient != nil {
		cardJSON := BuildCronTaskResultCard(task, exec)
		if sendErr := s.larkClient.SendCardToChat(ctx, chatID, "", cardJSON); sendErr != nil {
			klog.Errorf("[Scheduler] 推送任务结果到飞书失败: %v", sendErr)
		}
	}
}

// AddTask 添加任务并动态注册到 cron
func (s *Scheduler) AddTask(task CronTask) error {
	if task.ID == "" {
		task.ID = uuid.New().String()
	}
	now := time.Now().Format(time.RFC3339)
	task.CreatedAt = now
	task.UpdatedAt = now

	if s.taskStore == nil {
		return fmt.Errorf("任务存储未初始化")
	}

	if err := s.taskStore.AddTask(task); err != nil {
		return err
	}

	// 如果调度器正在运行且任务启用，动态注册
	s.mu.RLock()
	running := s.running
	s.mu.RUnlock()

	if running && s.cron != nil && task.Enabled {
		if err := s.registerCronTask(task); err != nil {
			klog.Warningf("[Scheduler] 动态注册任务失败 %s: %v", task.Name, err)
			return err
		}
	}

	klog.Infof("[Scheduler] 已添加自定义任务: %s (id=%s)", task.Name, task.ID)
	return nil
}

// RemoveTask 删除任务并从 cron 移除
func (s *Scheduler) RemoveTask(id string) error {
	if s.taskStore == nil {
		return fmt.Errorf("任务存储未初始化")
	}

	// 从 cron 移除
	s.mu.Lock()
	if entryID, ok := s.cronEntryMap[id]; ok && s.cron != nil {
		s.cron.Remove(entryID)
		delete(s.cronEntryMap, id)
	}
	s.mu.Unlock()

	return s.taskStore.RemoveTask(id)
}

// UpdateTask 更新任务（先移除旧的 cron entry 再重新注册）
func (s *Scheduler) UpdateTask(task CronTask) error {
	if s.taskStore == nil {
		return fmt.Errorf("任务存储未初始化")
	}

	task.UpdatedAt = time.Now().Format(time.RFC3339)

	// 从 cron 移除旧 entry
	s.mu.Lock()
	if entryID, ok := s.cronEntryMap[task.ID]; ok && s.cron != nil {
		s.cron.Remove(entryID)
		delete(s.cronEntryMap, task.ID)
	}
	running := s.running
	s.mu.Unlock()

	if err := s.taskStore.UpdateTask(task); err != nil {
		return err
	}

	// 重新注册
	if running && s.cron != nil && task.Enabled {
		if err := s.registerCronTask(task); err != nil {
			klog.Warningf("[Scheduler] 重新注册任务失败 %s: %v", task.Name, err)
		}
	}

	return nil
}

// TriggerTask 手动触发自定义任务
func (s *Scheduler) TriggerTask(id string) error {
	if s.taskStore == nil {
		return fmt.Errorf("任务存储未初始化")
	}

	task := s.taskStore.GetTask(id)
	if task == nil {
		return fmt.Errorf("任务不存在: %s", id)
	}

	go s.executeCronTask(*task)
	return nil
}

// GetCronTasks 获取所有自定义任务
func (s *Scheduler) GetCronTasks() []CronTask {
	if s.taskStore == nil {
		return nil
	}
	return s.taskStore.GetTasks()
}

// GetCronTaskHistory 获取任务执行历史
func (s *Scheduler) GetCronTaskHistory(id string, limit int) ([]CronTaskExecution, error) {
	if s.taskStore == nil {
		return nil, fmt.Errorf("任务存储未初始化")
	}
	return s.taskStore.GetHistory(id, limit)
}

// resolveHostFilter 从 hosts 中匹配 hostFilter
func (s *Scheduler) resolveHostFilter(filter string) *lark.SSHHostConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()

	filter = strings.TrimSpace(filter)
	for _, h := range s.hosts {
		if h.Name == filter || h.IP == filter {
			return &lark.SSHHostConfig{
				ID:       h.ID,
				Name:     h.Name,
				IP:       h.IP,
				Port:     h.Port,
				Username: h.Username,
				Password: h.Password,
				KeyPath:  h.KeyPath,
				AuthType: h.AuthType,
			}
		}
	}
	return nil
}

// truncateStr 截断字符串
func truncateStr(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}
