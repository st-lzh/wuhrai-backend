// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     https://github.com/st-lzh/kubelet-wuhrai/blob/main/LICENSE
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//
// This software is based on kubectl-ai by Google Cloud Platform:
// https://github.com/GoogleCloudPlatform/kubectl-ai

package tools

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"html/template"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/st-lzh/kubelet-wuhrai/gollm"
	"github.com/st-lzh/kubelet-wuhrai/pkg/security"
	"github.com/st-lzh/kubelet-wuhrai/pkg/ssh"
	"github.com/st-lzh/kubelet-wuhrai/pkg/ui"
	"k8s.io/klog/v2"
)

func init() {
	RegisterTool(&BashTool{})
}

const (
	defaultBashBin        = "/bin/bash"
	defaultCommandTimeout = 8 * time.Minute
)

// Find the bash executable path using exec.LookPath.
// On some systems (like NixOS), executables might not be in standard locations like /bin/bash.
func lookupBashBin() string {
	actualBashPath, err := exec.LookPath("bash")
	if err != nil {
		klog.Warningf("'bash' not found in PATH, defaulting to %s: %v", defaultBashBin, err)
		return defaultBashBin
	}
	return actualBashPath
}

// expandShellVar expands shell variables and syntax using bash
func expandShellVar(value string) (string, error) {
	if strings.Contains(value, "~") {
		if len(value) >= 2 && value[0] == '~' && os.IsPathSeparator(value[1]) {
			if runtime.GOOS == "windows" {
				value = filepath.Join(os.Getenv("USERPROFILE"), value[2:])
			} else {
				value = filepath.Join(os.Getenv("HOME"), value[2:])
			}
		}
	}
	return os.ExpandEnv(value), nil
}

type BashTool struct{}

func (t *BashTool) Name() string {
	return "bash"
}

func (t *BashTool) Description() string {
	return "Executes a bash command. Use this tool only when you need to execute a shell command."
}

func (t *BashTool) FunctionDefinition() *gollm.FunctionDefinition {
	return &gollm.FunctionDefinition{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters: &gollm.Schema{
			Type: gollm.TypeObject,
			Properties: map[string]*gollm.Schema{
				"command": {
					Type:        gollm.TypeString,
					Description: `The bash command to execute.`,
				},
				"modifies_resource": {
					Type: gollm.TypeString,
					Description: `Whether the command modifies a kubernetes resource.
Possible values:
- "yes" if the command modifies a resource
- "no" if the command does not modify a resource
- "unknown" if the command's effect on the resource is unknown
`,
				},
			},
		},
	}
}

func (t *BashTool) Run(ctx context.Context, args map[string]any) (any, error) {
	// 防御：context 里可能没有 kubeconfig / workDir（central-server 模式常态），
	// args 里也可能没有 command（LLM 误调用），都要兜底，避免 nil panic 让整个 /api/stream 500
	kubeconfig, _ := ctx.Value(KubeconfigKey).(string)
	workDir, _ := ctx.Value(WorkDirKey).(string)
	command, _ := args["command"].(string)
	if strings.TrimSpace(command) == "" {
		klog.Warningf("[BashTool] 收到空 command 调用 args=%+v，返回错误而不是 panic", args)
		return &ExecResult{
			Command: "",
			Error:   "bash 工具调用缺少必填参数 'command'。请在 function-call 的 arguments 里提供 command 字段，例如：{\"command\":\"df -h\"}。",
		}, nil
	}

	// 🔐 安全验证
	validator := security.NewCommandValidator(security.GetConfigManager())
	if err := validator.ValidateCommand(command); err != nil {
		klog.Warningf("命令安全验证失败: %v", err)
		return &ExecResult{Command: command, Error: fmt.Sprintf("安全验证失败: %v", err)}, nil
	}

	// 🔍 审计日志
	auditor := security.NewAuditLogger(security.GetConfigManager())

	if strings.Contains(command, "kubectl edit") {
		auditor.LogCommand(actorSubject(ctx), command, "rejected", false)
		return &ExecResult{Command: command, Error: "interactive mode not supported for kubectl, please use non-interactive commands"}, nil
	}
	if strings.Contains(command, "kubectl port-forward") {
		auditor.LogCommand(actorSubject(ctx), command, "rejected", false)
		return &ExecResult{Command: command, Error: "port-forwarding is not allowed because assistant is running in an unattended mode, please try some other alternative"}, nil
	}

	// >>> SSH 远程执行分支 <<<
	hostConfig, _ := ctx.Value(HostConfigKey).(*ssh.HostConfig)
	sshPool, _ := ctx.Value(SSHPoolKey).(*ssh.Pool)
	if hostConfig != nil && sshPool != nil {
		klog.V(2).Infof("[BashTool] SSH远程执行: %s@%s:%d command=%s", hostConfig.Username, hostConfig.IP, hostConfig.Port, command)
		executor := ssh.NewExecutor(sshPool)
		sshResult := executor.Execute(ctx, hostConfig, &ssh.ExecOptions{
			Command: command,
			Timeout: defaultCommandTimeout,
		})
		if sshResult.ExitCode == 0 && sshResult.Error == "" {
			auditor.LogCommand(actorSubject(ctx), command, "success", true)
		} else {
			auditor.LogCommand(actorSubject(ctx), command, "failed", false)
		}
		// 转换为 tools.ExecResult 保持 AI 看到相同格式
		return &ExecResult{
			Command:  command,
			Stdout:   sshResult.Stdout,
			Stderr:   sshResult.Stderr,
			ExitCode: sshResult.ExitCode,
			Error:    sshResult.Error,
		}, nil
	}

	// >>> 本地执行路径 <<<
	execCtx, cancel := context.WithTimeout(ctx, defaultCommandTimeout)
	defer cancel()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(execCtx, os.Getenv("COMSPEC"), "/c", command)
	} else {
		cmd = exec.CommandContext(execCtx, lookupBashBin(), "-c", command)
	}
	cmd.Dir = workDir
	cmd.Env = os.Environ()
	if kubeconfig != "" {
		kubeconfig, err := expandShellVar(kubeconfig)
		if err != nil {
			auditor.LogCommand(actorSubject(ctx), command, "failed", false)
			return nil, err
		}
		cmd.Env = append(cmd.Env, "KUBECONFIG="+kubeconfig)
	}

	result, err := executeCommand(cmd)
	if err != nil || result.Error != "" {
		auditor.LogCommand(actorSubject(ctx), command, "failed", false)
	} else {
		auditor.LogCommand(actorSubject(ctx), command, "success", true)
	}
	return result, err
}

type ExecResult struct {
	Command    string `json:"command,omitempty"`
	Error      string `json:"error,omitempty"`
	Stdout     string `json:"stdout,omitempty"`
	Stderr     string `json:"stderr,omitempty"`
	ExitCode   int    `json:"exit_code,omitempty"`
	StreamType string `json:"stream_type,omitempty"`
	DryRun     bool   `json:"dry_run,omitempty"` // 设为 true 表示该结果是 dry-run 渲染，未实际执行

	// Skipped 表示主步骤因幂等检查通过而被短路（idempotent precondition）。
	// 此时 Stdout 含简要说明，ExitCode/Stderr 为零。仅由 SkillTool.runShellFamily 设置。
	Skipped bool `json:"skipped,omitempty"`

	// Outputs 是 skill 通过 SkillConfig.Outputs 提取的命名变量；
	// 供 pre/post hooks（P1-2）以及未来的 skill chain 消费。
	Outputs map[string]any `json:"outputs,omitempty"`

	// Steps 记录 pre/post/on_failure hook 的执行摘要（按时间顺序）。
	// 主步骤的状态仍在顶层字段（Stdout/Stderr/ExitCode/Outputs）暴露，不重复进 Steps。
	Steps []*StepResult `json:"steps,omitempty"`
}

func (e *ExecResult) String() string {
	return fmt.Sprintf("Command: %q\nError: %q\nStdout: %q\nStderr: %q\nExitCode: %d\nStreamType: %q}", e.Command, e.Error, e.Stdout, e.Stderr, e.ExitCode, e.StreamType)
}

var _ ui.CanFormatAsHTML = &ExecResult{}

func (e *ExecResult) FormatAsHTML() template.HTML {
	return template.HTML("<pre><code>" + template.HTMLEscapeString(e.Stdout) + "</code></pre>")
}

func IsInteractiveCommand(command string) (bool, error) {
	// Inline isKubectlCommand logic
	words := strings.Fields(command)
	if len(words) == 0 {
		return false, nil
	}
	base := filepath.Base(words[0])
	if base != "kubectl" {
		return false, nil
	}

	isExec := strings.Contains(command, " exec ") && strings.Contains(command, " -it")
	isPortForward := strings.Contains(command, " port-forward ")
	isEdit := strings.Contains(command, " edit ")

	if isExec || isPortForward || isEdit {
		return true, fmt.Errorf("interactive mode not supported for kubectl, please use non-interactive commands")
	}
	return false, nil
}

func executeCommand(cmd *exec.Cmd) (*ExecResult, error) {
	command := strings.Join(cmd.Args, " ")

	if isInteractive, err := IsInteractiveCommand(command); isInteractive {
		return &ExecResult{Command: command, Error: err.Error()}, nil
	}

	isWatch := strings.Contains(command, " get ") && strings.Contains(command, " -w")
	isLogs := strings.Contains(command, " logs ") && strings.Contains(command, " -f")
	isAttach := strings.Contains(command, " attach ")

	// Handle streaming commands
	if isWatch || isLogs || isAttach {
		// Create a context with timeout
		ctx, cancel := context.WithTimeout(context.Background(), defaultCommandTimeout)
		defer cancel()

		// Create pipes for stdout and stderr
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return nil, fmt.Errorf("creating stdout pipe: %w", err)
		}
		stderr, err := cmd.StderrPipe()
		if err != nil {
			return nil, fmt.Errorf("creating stderr pipe: %w", err)
		}

		if err := cmd.Start(); err != nil {
			return nil, fmt.Errorf("starting command: %w", err)
		}

		// Read output in goroutines
		var stdoutBuilder, stderrBuilder strings.Builder
		stdoutDone := make(chan struct{})
		stderrDone := make(chan struct{})
		isTimeout := false

		go func() {
			scanner := bufio.NewScanner(stdout)
			for scanner.Scan() {
				if isTimeout {
					// Stop reading if timeout occurred
					return
				}
				line := scanner.Text() + "\n"
				fmt.Print(line)
				stdoutBuilder.WriteString(line)
			}
			close(stdoutDone)
		}()

		go func() {
			scanner := bufio.NewScanner(stderr)
			for scanner.Scan() {
				if isTimeout {
					// Stop reading if timeout occurred
					return
				}
				line := scanner.Text() + "\n"
				fmt.Fprint(os.Stderr, line)
				stderrBuilder.WriteString(line)
			}
			close(stderrDone)
		}()

		// Wait for either timeout or command completion
		select {
		case <-ctx.Done():
			isTimeout = true
			// Kill the process immediately on timeout
			if cmd.Process != nil {
				cmd.Process.Kill()
				cmd.Wait()
			}
			// Return timeout message to be displayed via UI
			return &ExecResult{
				Command:    command,
				Error:      "命令执行超时（8 分钟）",
				Stdout:     stdoutBuilder.String(),
				Stderr:     stderrBuilder.String(),
				StreamType: "timeout",
			}, nil
		case <-stdoutDone:
			<-stderrDone // Wait for stderr to finish too
		}

		// Ensure the command is terminated
		if cmd.Process != nil {
			cmd.Process.Kill()
			cmd.Wait()
		}

		results := &ExecResult{
			Command: command,
			Stdout:  stdoutBuilder.String(),
			Stderr:  stderrBuilder.String(),
		}
		if isWatch {
			results.StreamType = "watch"
		} else if isLogs {
			results.StreamType = "logs"
		} else if isAttach {
			results.StreamType = "attach"
		}
		return results, nil
	}

	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	results := &ExecResult{
		Command: command,
	}
	if err := cmd.Run(); err != nil {
		if exitError, ok := err.(*exec.ExitError); ok {
			results.ExitCode = exitError.ExitCode()
			results.Error = exitError.Error()
			results.Stderr = string(exitError.Stderr)
		} else {
			return nil, err
		}
	}
	results.Stdout = stdout.String()
	results.Stderr = stderr.String()
	return results, nil
}

func (t *BashTool) IsInteractive(args map[string]any) (bool, error) {
	commandVal, ok := args["command"]
	if !ok || commandVal == nil {
		return false, nil
	}

	command, ok := commandVal.(string)
	if !ok {
		return false, nil
	}

	return IsInteractiveCommand(command)
}

// CheckModifiesResource determines if the command modifies resources or poses risk
// This is used for permission checks before command execution
// Returns "yes", "no", or "unknown"
func (t *BashTool) CheckModifiesResource(args map[string]any) string {
	command, ok := args["command"].(string)
	if !ok {
		return "unknown"
	}

	if strings.Contains(command, "kubectl") {
		return kubectlModifiesResource(command)
	}

	// 使用风险评估器检测高风险命令
	assessment := security.AssessCommandRisk(command)
	if assessment.NeedsApproval() {
		return "yes"
	}

	return "no"
}

// AssessRisk 返回命令的详细风险评估（供审批流程获取风险描述）
func (t *BashTool) AssessRisk(args map[string]any) *security.RiskAssessment {
	command, ok := args["command"].(string)
	if !ok {
		return nil
	}
	return security.AssessCommandRisk(command)
}
