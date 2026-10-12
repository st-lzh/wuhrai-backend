package tools

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"text/template"
	"time"

	"github.com/st-lzh/kubelet-wuhrai/pkg/security"
	"github.com/st-lzh/kubelet-wuhrai/pkg/ssh"
	"k8s.io/klog/v2"
)

// httpClientFactory 在测试中可被替换为 mock；生产路径使用 defaultHTTPClient
var httpClientFactory = func(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout}
}

// runShellLocal 在本地 bash 中执行命令
func runShellLocal(ctx context.Context, command string, envInject map[string]string, workDir string, timeoutSec int) (*ExecResult, error) {
	cmdCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
	defer cancel()

	cmd := exec.CommandContext(cmdCtx, lookupBashBin(), "-c", command)
	if workDir != "" {
		cmd.Dir = workDir
	}
	cmd.Env = os.Environ()
	for k, v := range envInject {
		expanded, err := expandShellVar(v)
		if err == nil {
			v = expanded
		}
		cmd.Env = append(cmd.Env, k+"="+v)
	}

	return executeCommand(cmd)
}

// runShellRemote 通过 SSH 在远端执行命令
func runShellRemote(ctx context.Context, hostConfig *ssh.HostConfig, pool *ssh.Pool, command string, envInject map[string]string, workDir string, timeoutSec int) (*ExecResult, error) {
	// 远端不能直接通过 cmd.Env 注入，因此把环境变量前缀拼到命令上
	finalCmd := command
	if len(envInject) > 0 {
		var prefix strings.Builder
		for k, v := range envInject {
			prefix.WriteString(k)
			prefix.WriteString("=")
			prefix.WriteString(v)
			prefix.WriteString(" ")
		}
		finalCmd = prefix.String() + command
	}

	klog.V(2).Infof("[SkillTool] SSH远程执行: %s@%s:%d cmd=%s", hostConfig.Username, hostConfig.IP, hostConfig.Port, finalCmd)

	executor := ssh.NewExecutor(pool)
	sshResult := executor.Execute(ctx, hostConfig, &ssh.ExecOptions{
		Command: finalCmd,
		Timeout: time.Duration(timeoutSec) * time.Second,
		WorkDir: workDir,
	})

	return &ExecResult{
		Command:  command,
		Stdout:   sshResult.Stdout,
		Stderr:   sshResult.Stderr,
		ExitCode: sshResult.ExitCode,
		Error:    sshResult.Error,
	}, nil
}

// runHTTP 处理 type=http 的 skill。它使用 net/http 发送请求，
// 不经过 shell，因此不受 bash 安全校验器影响——风险控制依赖 skill 级 approval 策略。
func (t *SkillTool) runHTTP(ctx context.Context, args map[string]any, auditor *security.AuditLogger, dryRun bool) (any, error) {
	url, err := renderTemplateString("url", t.config.Executor.URL, args)
	if err != nil {
		return &ExecResult{Error: fmt.Sprintf("URL 模板渲染失败: %v", err)}, nil
	}
	method := t.config.Executor.Method

	var bodyStr string
	var body io.Reader
	if t.config.Executor.Body != "" {
		bodyStr, err = renderTemplateString("body", t.config.Executor.Body, args)
		if err != nil {
			return &ExecResult{Error: fmt.Sprintf("body 模板渲染失败: %v", err)}, nil
		}
		body = bytes.NewBufferString(bodyStr)
	}

	commandRepr := fmt.Sprintf("HTTP %s %s", method, url)

	if dryRun {
		auditor.LogCommand(actorSubject(ctx), commandRepr, "dry_run", true)
		summary := fmt.Sprintf("[dry-run] 将发送: %s\nheaders: %d 项\nbody: %s",
			commandRepr, len(t.config.Executor.Headers), bodyStr)
		return &ExecResult{Command: commandRepr, Stdout: summary, DryRun: true}, nil
	}

	if denied, reason := t.gateApproval(ctx, commandRepr); denied {
		auditor.LogCommand(actorSubject(ctx), commandRepr, "rejected", false)
		return &ExecResult{Command: commandRepr, Error: fmt.Sprintf("审批未通过: %s", reason)}, nil
	}

	timeout := time.Duration(t.config.Executor.Timeout) * time.Second
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, method, url, body)
	if err != nil {
		auditor.LogCommand(actorSubject(ctx), commandRepr, "failed", false)
		return &ExecResult{Command: commandRepr, Error: fmt.Sprintf("构造请求失败: %v", err)}, nil
	}
	for hk, hv := range t.config.Executor.Headers {
		hvRendered, err := renderTemplateString("header:"+hk, hv, args)
		if err != nil {
			auditor.LogCommand(actorSubject(ctx), commandRepr, "failed", false)
			return &ExecResult{Command: commandRepr, Error: fmt.Sprintf("header %s 模板渲染失败: %v", hk, err)}, nil
		}
		req.Header.Set(hk, hvRendered)
	}

	klog.V(2).Infof("[SkillTool] HTTP 请求: %s headers=%d", commandRepr, len(req.Header))

	client := httpClientFactory(timeout)
	resp, err := client.Do(req)
	if err != nil {
		auditor.LogCommand(actorSubject(ctx), commandRepr, "failed", false)
		return &ExecResult{Command: commandRepr, Error: fmt.Sprintf("HTTP 请求失败: %v", err)}, nil
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		auditor.LogCommand(actorSubject(ctx), commandRepr, "failed", false)
		return &ExecResult{Command: commandRepr, Error: fmt.Sprintf("读取响应失败: %v", err)}, nil
	}

	stdout := fmt.Sprintf("HTTP/%d.%d %d %s\n%s", resp.ProtoMajor, resp.ProtoMinor, resp.StatusCode, resp.Status, string(respBody))

	result := &ExecResult{
		Command: commandRepr,
		Stdout:  stdout,
	}
	if resp.StatusCode >= 400 {
		result.ExitCode = resp.StatusCode
		result.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
		auditor.LogCommand(actorSubject(ctx), commandRepr, "failed", false)
	} else {
		auditor.LogCommand(actorSubject(ctx), commandRepr, "success", true)
	}
	applyOutputs(result, t.config.Outputs)
	return result, nil
}

// renderTemplateString 渲染单个字符串模板。HTTP 字段不做 shell 转义，
// 调用方需要自行确保模板使用安全（如 URL 编码字段）。
func renderTemplateString(name, tmplStr string, args map[string]any) (string, error) {
	tmpl, err := template.New(name).Parse(tmplStr)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, args); err != nil {
		return "", err
	}
	return buf.String(), nil
}
