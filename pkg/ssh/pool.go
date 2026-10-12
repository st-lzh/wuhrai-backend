// Package ssh 提供 SSH 连接池管理。
// 支持连接复用、健康检查、空闲清理。
package ssh

import (
	"context"
	"fmt"
	"net"
	"os"
	"sync"
	"time"

	"github.com/st-lzh/kubelet-wuhrai/pkg/metrics"
	"github.com/st-lzh/kubelet-wuhrai/pkg/secrets"
	"golang.org/x/crypto/ssh"
	"k8s.io/klog/v2"
)

// connEntry 连接池中的一条连接
type connEntry struct {
	client   *ssh.Client
	host     string // "ip:port"
	lastUsed time.Time
}

// PoolStats 连接池统计
type PoolStats struct {
	TotalConns  int            `json:"totalConns"`
	ActiveHosts int            `json:"activeHosts"`
	PerHost     map[string]int `json:"perHost"`
}

// Pool SSH 连接池
type Pool struct {
	config *PoolConfig

	mu    sync.Mutex
	conns map[string][]*connEntry // key: "ip:port"

	closed chan struct{}
	wg     sync.WaitGroup
}

// NewPool 创建 SSH 连接池
func NewPool(config *PoolConfig) *Pool {
	if config == nil {
		config = DefaultPoolConfig()
	}
	p := &Pool{
		config: config,
		conns:  make(map[string][]*connEntry),
		closed: make(chan struct{}),
	}
	// 启动后台健康检查
	p.wg.Add(1)
	go p.healthCheckLoop()
	return p
}

// Get 从池中获取一个 SSH 连接（复用或新建）
func (p *Pool) Get(ctx context.Context, host *HostConfig) (*ssh.Client, error) {
	key := fmt.Sprintf("%s:%d", host.IP, host.Port)

	p.mu.Lock()
	// 尝试复用已有连接
	if entries, ok := p.conns[key]; ok && len(entries) > 0 {
		for i, entry := range entries {
			if p.isAlive(entry.client) {
				entry.lastUsed = time.Now()
				klog.V(4).Infof("[SSH Pool] 复用连接: %s", key)
				p.mu.Unlock()
				metrics.SSHSessionsTotal.Inc("reused")
				return entry.client, nil
			}
			// 连接已断开，移除
			entry.client.Close()
			p.conns[key] = append(entries[:i], entries[i+1:]...)
			klog.V(4).Infof("[SSH Pool] 移除断开的连接: %s", key)
			break
		}
	}
	p.mu.Unlock()

	// 新建连接：度量 dial 耗时与结果
	dialStart := time.Now()
	client, err := p.dial(ctx, host)
	dialElapsed := time.Since(dialStart).Seconds()
	if err != nil {
		metrics.SSHDialDuration.Observe(dialElapsed, "fail")
		metrics.SSHSessionsTotal.Inc("error")
		return nil, err
	}
	metrics.SSHDialDuration.Observe(dialElapsed, "ok")
	metrics.SSHSessionsTotal.Inc("dialed")

	p.mu.Lock()
	p.conns[key] = append(p.conns[key], &connEntry{
		client:   client,
		host:     key,
		lastUsed: time.Now(),
	})
	klog.V(2).Infof("[SSH Pool] 新建连接: %s (当前池中该主机连接数: %d)", key, len(p.conns[key]))
	p.mu.Unlock()
	p.refreshActiveGauge()

	return client, nil
}

// refreshActiveGauge 在新建 / 清理后同步活跃连接数 gauge。
// 注意：调用者不应持有 p.mu。
func (p *Pool) refreshActiveGauge() {
	p.mu.Lock()
	total := 0
	for _, entries := range p.conns {
		total += len(entries)
	}
	p.mu.Unlock()
	metrics.SSHConnectionsActive.Set(float64(total))
}

// dial 建立新的 SSH 连接。
//
// host.JumpHost 非 nil 时走"本地 → 跳板 → 目标"链：先打通到跳板的 SSH，
// 再用跳板的 *ssh.Client.Dial 拉出一条 net.Conn 到目标，最后在该 conn 上
// 跑 SSH 握手得到目标 client。跳板连接关闭由目标 client 关闭时连带触发。
func (p *Pool) dial(ctx context.Context, host *HostConfig) (*ssh.Client, error) {
	config, err := p.buildClientConfig(ctx, host)
	if err != nil {
		return nil, err
	}

	addr := fmt.Sprintf("%s:%d", host.IP, host.Port)
	dialer := net.Dialer{Timeout: p.config.ConnectTimeout}

	var underlying net.Conn
	if host.JumpHost == nil {
		underlying, err = dialer.DialContext(ctx, "tcp", addr)
		if err != nil {
			return nil, fmt.Errorf("TCP连接失败 %s: %w", addr, err)
		}
	} else {
		// 走跳板：先确保跳板 client 已就绪（也走 pool 复用）。
		// JumpHost 自带 JumpHost 字段被忽略——不开放多级嵌套。
		jumpCfg := *host.JumpHost
		jumpCfg.JumpHost = nil
		jumpClient, err := p.Get(ctx, &jumpCfg)
		if err != nil {
			return nil, fmt.Errorf("跳板机连接失败 %s@%s:%d: %w",
				jumpCfg.Username, jumpCfg.IP, jumpCfg.Port, err)
		}
		// 通过跳板 SSH 通道 dial 目标 TCP；jumpClient.Dial 不带 timeout，
		// 用一个 done channel 做兜底中断。
		type dialResult struct {
			conn net.Conn
			err  error
		}
		done := make(chan dialResult, 1)
		go func() {
			c, e := jumpClient.Dial("tcp", addr)
			done <- dialResult{conn: c, err: e}
		}()
		select {
		case r := <-done:
			if r.err != nil {
				return nil, fmt.Errorf("通过跳板 dial 目标失败 %s: %w", addr, r.err)
			}
			underlying = r.conn
		case <-ctx.Done():
			return nil, fmt.Errorf("通过跳板 dial 目标超时 %s: %w", addr, ctx.Err())
		case <-time.After(p.config.ConnectTimeout):
			return nil, fmt.Errorf("通过跳板 dial 目标超时 %s (jumphost=%s:%d)",
				addr, jumpCfg.IP, jumpCfg.Port)
		}
		klog.V(2).Infof("[SSH Pool] 跳板 dial 成功: %s → %s", jumpCfg.IP, addr)
	}

	sshConn, chans, reqs, err := ssh.NewClientConn(underlying, addr, config)
	if err != nil {
		underlying.Close()
		return nil, fmt.Errorf("SSH握手失败 %s: %w", addr, err)
	}

	client := ssh.NewClient(sshConn, chans, reqs)
	via := ""
	if host.JumpHost != nil {
		via = fmt.Sprintf(" via %s@%s", host.JumpHost.Username, host.JumpHost.IP)
	}
	klog.V(2).Infof("[SSH Pool] 连接建立成功: %s@%s%s", host.Username, addr, via)
	return client, nil
}

// buildClientConfig 把 HostConfig 上的认证字段（含 secret:// URI）翻译成
// *ssh.ClientConfig。跳板和目标各调一次。
func (p *Pool) buildClientConfig(ctx context.Context, host *HostConfig) (*ssh.ClientConfig, error) {
	config := &ssh.ClientConfig{
		User:            host.Username,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), // 生产环境应使用 known_hosts
		Timeout:         p.config.ConnectTimeout,
	}

	resolvedPassword, err := secrets.Default().Resolve(ctx, host.Password)
	if err != nil {
		return nil, fmt.Errorf("解析 SSH 密码 secret 失败: %w", err)
	}

	switch host.AuthType {
	case "password":
		config.Auth = []ssh.AuthMethod{ssh.Password(resolvedPassword)}
	case "key":
		var key []byte
		if secrets.IsURI(host.KeyPath) {
			pem, err := secrets.Default().Resolve(ctx, host.KeyPath)
			if err != nil {
				return nil, fmt.Errorf("解析 SSH 密钥 secret 失败: %w", err)
			}
			key = []byte(pem)
		} else {
			key, err = os.ReadFile(host.KeyPath)
			if err != nil {
				return nil, fmt.Errorf("读取SSH密钥文件失败 %s: %w", host.KeyPath, err)
			}
		}
		signer, err := ssh.ParsePrivateKey(key)
		if err != nil {
			if resolvedPassword != "" {
				signer, err = ssh.ParsePrivateKeyWithPassphrase(key, []byte(resolvedPassword))
				if err != nil {
					return nil, fmt.Errorf("解析SSH密钥失败: %w", err)
				}
			} else {
				return nil, fmt.Errorf("解析SSH密钥失败: %w", err)
			}
		}
		config.Auth = []ssh.AuthMethod{ssh.PublicKeys(signer)}
	default:
		return nil, fmt.Errorf("不支持的认证类型: %s", host.AuthType)
	}
	return config, nil
}

// isAlive 检查 SSH 连接是否存活
func (p *Pool) isAlive(client *ssh.Client) bool {
	if client == nil {
		return false
	}
	// 通过创建一个 session 来检测连接存活
	session, err := client.NewSession()
	if err != nil {
		return false
	}
	session.Close()
	return true
}

// healthCheckLoop 后台定期清理过期和断开的连接
func (p *Pool) healthCheckLoop() {
	defer p.wg.Done()
	ticker := time.NewTicker(p.config.HealthCheckInterval)
	defer ticker.Stop()

	for {
		select {
		case <-p.closed:
			return
		case <-ticker.C:
			p.cleanup()
		}
	}
}

// cleanup 清理过期和断开的连接
func (p *Pool) cleanup() {
	p.mu.Lock()
	now := time.Now()
	for key, entries := range p.conns {
		var alive []*connEntry
		for _, entry := range entries {
			if now.Sub(entry.lastUsed) > p.config.MaxIdleTime {
				klog.V(4).Infof("[SSH Pool] 关闭空闲连接: %s (空闲 %v)", key, now.Sub(entry.lastUsed))
				entry.client.Close()
				continue
			}
			if !p.isAlive(entry.client) {
				klog.V(4).Infof("[SSH Pool] 关闭断开的连接: %s", key)
				entry.client.Close()
				continue
			}
			alive = append(alive, entry)
		}
		if len(alive) == 0 {
			delete(p.conns, key)
		} else {
			p.conns[key] = alive
		}
	}
	total := 0
	for _, entries := range p.conns {
		total += len(entries)
	}
	p.mu.Unlock()
	metrics.SSHConnectionsActive.Set(float64(total))
}

// Stats 返回连接池统计信息
func (p *Pool) Stats() *PoolStats {
	p.mu.Lock()
	defer p.mu.Unlock()

	stats := &PoolStats{
		PerHost: make(map[string]int),
	}
	for key, entries := range p.conns {
		stats.PerHost[key] = len(entries)
		stats.TotalConns += len(entries)
	}
	stats.ActiveHosts = len(p.conns)
	return stats
}

// Close 关闭连接池及所有连接
func (p *Pool) Close() {
	close(p.closed)
	p.wg.Wait()

	p.mu.Lock()
	defer p.mu.Unlock()

	for key, entries := range p.conns {
		for _, entry := range entries {
			entry.client.Close()
		}
		delete(p.conns, key)
	}
	metrics.SSHConnectionsActive.Set(0)
	klog.V(2).Info("[SSH Pool] 连接池已关闭")
}
