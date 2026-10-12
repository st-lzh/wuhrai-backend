package scheduler

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"k8s.io/klog/v2"
	"sigs.k8s.io/yaml"
)

// TaskStore 任务持久化存储
type TaskStore struct {
	filePath   string // crontab.yaml 路径
	historyDir string // cron-history/ 目录
	mu         sync.RWMutex
	tasks      []CronTask
}

// NewTaskStore 创建任务存储
func NewTaskStore(filePath string) *TaskStore {
	historyDir := filepath.Join(filepath.Dir(filePath), "cron-history")
	return &TaskStore{
		filePath:   filePath,
		historyDir: historyDir,
	}
}

// LoadTasks 从 YAML 文件加载任务
func (s *TaskStore) LoadTasks() ([]CronTask, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	data, err := os.ReadFile(s.filePath)
	if err != nil {
		if os.IsNotExist(err) {
			klog.V(2).Infof("[TaskStore] crontab 文件不存在，跳过: %s", s.filePath)
			s.tasks = nil
			return nil, nil
		}
		return nil, fmt.Errorf("读取 crontab 文件失败: %w", err)
	}

	var file CronTaskFile
	if err := yaml.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("解析 crontab YAML 失败: %w", err)
	}

	s.tasks = file.Tasks
	return file.Tasks, nil
}

// SaveTasks 写回 YAML 文件
func (s *TaskStore) SaveTasks() error {
	s.mu.RLock()
	file := CronTaskFile{Tasks: s.tasks}
	s.mu.RUnlock()

	data, err := yaml.Marshal(file)
	if err != nil {
		return fmt.Errorf("序列化 crontab YAML 失败: %w", err)
	}

	// 确保目录存在
	dir := filepath.Dir(s.filePath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("创建目录失败: %w", err)
	}

	if err := os.WriteFile(s.filePath, data, 0644); err != nil {
		return fmt.Errorf("写入 crontab 文件失败: %w", err)
	}

	return nil
}

// GetTasks 获取所有任务
func (s *TaskStore) GetTasks() []CronTask {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := make([]CronTask, len(s.tasks))
	copy(result, s.tasks)
	return result
}

// GetTask 按 ID 获取任务
func (s *TaskStore) GetTask(id string) *CronTask {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for i := range s.tasks {
		if s.tasks[i].ID == id {
			task := s.tasks[i]
			return &task
		}
	}
	return nil
}

// AddTask 添加任务并持久化
func (s *TaskStore) AddTask(task CronTask) error {
	s.mu.Lock()
	// 检查 ID 重复
	for _, t := range s.tasks {
		if t.ID == task.ID {
			s.mu.Unlock()
			return fmt.Errorf("任务 ID 已存在: %s", task.ID)
		}
	}
	s.tasks = append(s.tasks, task)
	s.mu.Unlock()

	return s.SaveTasks()
}

// UpdateTask 更新任务并持久化
func (s *TaskStore) UpdateTask(task CronTask) error {
	s.mu.Lock()
	found := false
	for i := range s.tasks {
		if s.tasks[i].ID == task.ID {
			s.tasks[i] = task
			found = true
			break
		}
	}
	s.mu.Unlock()

	if !found {
		return fmt.Errorf("任务不存在: %s", task.ID)
	}

	return s.SaveTasks()
}

// RemoveTask 删除任务并持久化
func (s *TaskStore) RemoveTask(id string) error {
	s.mu.Lock()
	found := false
	for i := range s.tasks {
		if s.tasks[i].ID == id {
			s.tasks = append(s.tasks[:i], s.tasks[i+1:]...)
			found = true
			break
		}
	}
	s.mu.Unlock()

	if !found {
		return fmt.Errorf("任务不存在: %s", id)
	}

	return s.SaveTasks()
}

// AppendExecution 追加执行记录到 JSONL 文件
func (s *TaskStore) AppendExecution(exec CronTaskExecution) {
	if err := os.MkdirAll(s.historyDir, 0755); err != nil {
		klog.Warningf("[TaskStore] 创建历史目录失败: %v", err)
		return
	}

	filePath := filepath.Join(s.historyDir, exec.TaskID+".jsonl")
	f, err := os.OpenFile(filePath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		klog.Warningf("[TaskStore] 打开历史文件失败: %v", err)
		return
	}
	defer f.Close()

	data, err := json.Marshal(exec)
	if err != nil {
		klog.Warningf("[TaskStore] 序列化执行记录失败: %v", err)
		return
	}

	f.Write(data)
	f.WriteString("\n")
}

// GetHistory 获取指定任务的执行历史（最近 limit 条）
func (s *TaskStore) GetHistory(taskID string, limit int) ([]CronTaskExecution, error) {
	filePath := filepath.Join(s.historyDir, taskID+".jsonl")

	f, err := os.Open(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("打开历史文件失败: %w", err)
	}
	defer f.Close()

	var allExecs []CronTaskExecution
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024) // 最大 1MB 行
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var exec CronTaskExecution
		if err := json.Unmarshal(line, &exec); err != nil {
			continue // 跳过解析失败的行
		}
		allExecs = append(allExecs, exec)
	}

	// 取最后 limit 条
	if limit > 0 && len(allExecs) > limit {
		allExecs = allExecs[len(allExecs)-limit:]
	}

	// 倒序返回（最新在前）
	for i, j := 0, len(allExecs)-1; i < j; i, j = i+1, j-1 {
		allExecs[i], allExecs[j] = allExecs[j], allExecs[i]
	}

	return allExecs, nil
}
