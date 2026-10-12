package network

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	sshpkg "github.com/st-lzh/kubelet-wuhrai/pkg/ssh"
)

// CommandResult 是一次网络 CLI 会话的真实结果。
type CommandResult struct {
	Output     string `json:"output"`
	Error      string `json:"error,omitempty"`
	DurationMS int64  `json:"durationMs"`
}

// Runner 通过已有 SSH 连接池在网络设备的交互式终端执行命令。
// 它不会解释自然语言，也不会绕过上层的命令校验与审批状态机。
type Runner struct{ pool *sshpkg.Pool }

// NewRunner 创建网络设备 CLI 执行器。
func NewRunner(pool *sshpkg.Pool) *Runner { return &Runner{pool: pool} }

func hostConfig(d Device) *sshpkg.HostConfig {
	authType := d.AuthType
	if authType == "" {
		authType = "password"
	}
	return &sshpkg.HostConfig{
		ID: d.ID, Name: d.Name, IP: d.ManagementIP, Port: d.Port,
		Username: d.Username, Password: d.PasswordRef, KeyPath: d.KeyRef, AuthType: authType,
	}
}

// Execute 在同一交互式 CLI 会话按顺序执行命令。
// 通过安静窗口判断一条命令输出结束，适配不支持 SSH exec channel 的交换机和防火墙。
func (r *Runner) Execute(ctx context.Context, d Device, commands []string, timeout time.Duration) CommandResult {
	start := time.Now()
	result := CommandResult{}
	if err := ValidateCommands(commands); err != nil {
		result.Error = err.Error()
		return result
	}
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	client, err := r.pool.Get(cmdCtx, hostConfig(d))
	if err != nil {
		result.Error = fmt.Sprintf("SSH 连接失败: %v", err)
		result.DurationMS = time.Since(start).Milliseconds()
		return result
	}
	session, err := client.NewSession()
	if err != nil {
		result.Error = fmt.Sprintf("创建 CLI 会话失败: %v", err)
		result.DurationMS = time.Since(start).Milliseconds()
		return result
	}
	defer session.Close()
	stdin, err := session.StdinPipe()
	if err != nil {
		result.Error = fmt.Sprintf("创建 CLI 输入失败: %v", err)
		return result
	}
	stdout, err := session.StdoutPipe()
	if err != nil {
		result.Error = fmt.Sprintf("创建 CLI 输出失败: %v", err)
		return result
	}
	stderr, err := session.StderrPipe()
	if err != nil {
		result.Error = fmt.Sprintf("创建 CLI 错误输出失败: %v", err)
		return result
	}
	if err := session.RequestPty("xterm", 120, 40, sshpkg.TerminalModes()); err != nil {
		result.Error = fmt.Sprintf("请求设备交互终端失败: %v", err)
		result.DurationMS = time.Since(start).Milliseconds()
		return result
	}
	if err := session.Shell(); err != nil {
		result.Error = fmt.Sprintf("启动设备 CLI 失败: %v", err)
		result.DurationMS = time.Since(start).Milliseconds()
		return result
	}

	var mu sync.Mutex
	var output bytes.Buffer
	copyOutput := func(reader io.Reader) {
		buf := make([]byte, 4096)
		for {
			n, readErr := reader.Read(buf)
			if n > 0 {
				mu.Lock()
				output.Write(buf[:n])
				mu.Unlock()
			}
			if readErr != nil {
				return
			}
		}
	}
	go copyOutput(stdout)
	go copyOutput(stderr)

	// 先关闭常见分页，失败也不会修改配置；未知设备会把错误作为输出返回。
	paging := pagingDisableCommand(NormalizeVendor(d.Vendor))
	if paging != "" {
		_, _ = io.WriteString(stdin, paging+"\n")
		_ = waitQuiet(cmdCtx, &mu, &output, 350*time.Millisecond)
	}
	for _, command := range commands {
		if _, err := io.WriteString(stdin, strings.TrimSpace(command)+"\n"); err != nil {
			result.Error = fmt.Sprintf("发送命令失败: %v", err)
			break
		}
		if err := waitQuiet(cmdCtx, &mu, &output, 700*time.Millisecond); err != nil {
			result.Error = fmt.Sprintf("等待命令输出失败: %v", err)
			break
		}
	}
	_ = session.Close()
	mu.Lock()
	result.Output = sanitizeTerminalOutput(output.String())
	mu.Unlock()
	result.DurationMS = time.Since(start).Milliseconds()
	return result
}

func waitQuiet(ctx context.Context, mu *sync.Mutex, output *bytes.Buffer, quiet time.Duration) error {
	lastSize := -1
	stableSince := time.Now()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			mu.Lock()
			size := output.Len()
			mu.Unlock()
			if size != lastSize {
				lastSize = size
				stableSince = time.Now()
			}
			if size > 0 && time.Since(stableSince) >= quiet {
				return nil
			}
		}
	}
}

func pagingDisableCommand(vendor string) string {
	switch vendor {
	case "huawei", "h3c", "ruijie", "maipu":
		return "screen-length 0 temporary"
	case "juniper":
		return "set cli screen-length 0"
	default:
		return "terminal length 0"
	}
}

func sanitizeTerminalOutput(s string) string {
	// 去除常见 ANSI CSI 控制序列，避免持久化终端颜色和光标指令。
	var out strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			i += 2
			for i < len(s) && !((s[i] >= 'A' && s[i] <= 'Z') || (s[i] >= 'a' && s[i] <= 'z')) {
				i++
			}
			continue
		}
		if s[i] != 0 {
			out.WriteByte(s[i])
		}
	}
	return strings.TrimSpace(out.String())
}
