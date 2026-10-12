package lark

import (
	"sync"
	"time"
)

// DedupCache 消息去重缓存
type DedupCache struct {
	cache   sync.Map
	ttl     time.Duration
	stopCh  chan struct{}
}

// NewDedupCache 创建消息去重缓存
func NewDedupCache(ttl time.Duration) *DedupCache {
	d := &DedupCache{
		ttl:    ttl,
		stopCh: make(chan struct{}),
	}
	go d.cleanupLoop()
	return d
}

// IsDuplicate 检查消息是否重复，如果不重复则标记为已处理
// 返回 true 表示重复消息
func (d *DedupCache) IsDuplicate(messageID string) bool {
	_, loaded := d.cache.LoadOrStore(messageID, time.Now())
	return loaded
}

// cleanupLoop 定期清理过期的缓存条目
func (d *DedupCache) cleanupLoop() {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			now := time.Now()
			d.cache.Range(func(key, value any) bool {
				if ts, ok := value.(time.Time); ok {
					if now.Sub(ts) > d.ttl {
						d.cache.Delete(key)
					}
				}
				return true
			})
		case <-d.stopCh:
			return
		}
	}
}

// Stop 停止清理协程
func (d *DedupCache) Stop() {
	close(d.stopCh)
}
