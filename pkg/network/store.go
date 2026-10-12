package network

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Store 使用单文件原子替换持久化网络域。它适合单个可信运维团队共享数据的部署模型。
type Store struct {
	mu       sync.RWMutex
	filePath string
	state    persistedState
}

// NewStore 打开或初始化网络状态文件；损坏文件会返回错误而不是静默清空。
func NewStore(dir string) (*Store, error) {
	if dir == "" {
		return nil, fmt.Errorf("网络数据目录不能为空")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("创建网络数据目录失败 %s: %w", dir, err)
	}
	s := &Store{filePath: filepath.Join(dir, "network-state.json")}
	data, err := os.ReadFile(s.filePath)
	if err != nil {
		if os.IsNotExist(err) {
			if err := s.saveLocked(); err != nil {
				return nil, err
			}
			return s, nil
		}
		return nil, fmt.Errorf("读取网络状态失败: %w", err)
	}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &s.state); err != nil {
			return nil, fmt.Errorf("解析网络状态失败（拒绝覆盖原文件）: %w", err)
		}
	}
	return s, nil
}

func (s *Store) saveLocked() error {
	data, err := json.MarshalIndent(s.state, "", "  ")
	if err != nil {
		return fmt.Errorf("编码网络状态失败: %w", err)
	}
	dir := filepath.Dir(s.filePath)
	tmp, err := os.CreateTemp(dir, ".network-state-*.tmp")
	if err != nil {
		return fmt.Errorf("创建网络状态临时文件失败: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("设置网络状态权限失败: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("写网络状态失败: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("同步网络状态失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("关闭网络状态临时文件失败: %w", err)
	}
	if err := os.Rename(tmpName, s.filePath); err != nil {
		return fmt.Errorf("原子替换网络状态失败: %w", err)
	}
	return nil
}

func newID(prefix string) string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
	}
	return prefix + "-" + hex.EncodeToString(b[:])
}

func cloneState(in persistedState) persistedState {
	data, _ := json.Marshal(in)
	var out persistedState
	_ = json.Unmarshal(data, &out)
	return out
}

func (s *Store) snapshot() persistedState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneState(s.state)
}

func (s *Store) mutate(fn func(*persistedState) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	before := cloneState(s.state)
	if err := fn(&s.state); err != nil {
		return err
	}
	if err := s.saveLocked(); err != nil {
		s.state = before
		return err
	}
	return nil
}
