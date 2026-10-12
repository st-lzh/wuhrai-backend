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
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"

	"github.com/st-lzh/kubelet-wuhrai/gollm"
	"github.com/st-lzh/kubelet-wuhrai/pkg/security"
	"github.com/st-lzh/kubelet-wuhrai/pkg/ssh"
	"k8s.io/klog/v2"
)

func init() {
	RegisterTool(&Kubectl{})
}

type Kubectl struct{}

func (t *Kubectl) Name() string {
	return "kubectl"
}

func (t *Kubectl) Description() string {
	return `Executes a kubectl command against the user's Kubernetes cluster. Use this tool only when you need to query or modify the state of the user's Kubernetes cluster.

IMPORTANT: Interactive commands are not supported in this environment. This includes:
- kubectl exec with -it flag (use non-interactive exec instead)
- kubectl edit (use kubectl get -o yaml, kubectl patch, or kubectl apply instead)
- kubectl port-forward (use alternative methods like NodePort or LoadBalancer)

For interactive operations, please use these non-interactive alternatives:
- Instead of 'kubectl edit', use 'kubectl get -o yaml' to view, 'kubectl patch' for targeted changes, or 'kubectl apply' to apply full changes
- Instead of 'kubectl exec -it', use 'kubectl exec' with a specific command
- Instead of 'kubectl port-forward', use service types like NodePort or LoadBalancer`
}

func (t *Kubectl) FunctionDefinition() *gollm.FunctionDefinition {
	return &gollm.FunctionDefinition{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters: &gollm.Schema{
			Type: gollm.TypeObject,
			Properties: map[string]*gollm.Schema{
				"command": {
					Type: gollm.TypeString,
					Description: `The complete kubectl command to execute. Prefer to use heredoc syntax for multi-line commands. Please include the kubectl prefix as well.

IMPORTANT: Do not use interactive commands. Instead:
- Use 'kubectl get -o yaml', 'kubectl patch', or 'kubectl apply' instead of 'kubectl edit'
- Use 'kubectl exec' with specific commands instead of 'kubectl exec -it'
- Use service types like NodePort or LoadBalancer instead of 'kubectl port-forward'

Examples:
user: what pods are running in the cluster?
assistant: kubectl get pods

user: what is the status of the pod my-pod?
assistant: kubectl get pod my-pod -o jsonpath='{.status.phase}'

user: I need to edit the pod configuration
assistant: # Option 1: Using patch for targeted changes
kubectl patch pod my-pod --patch '{"spec":{"containers":[{"name":"main","image":"new-image"}]}}'

# Option 2: Using get and apply for full changes
kubectl get pod my-pod -o yaml > pod.yaml
# Edit pod.yaml locally
kubectl apply -f pod.yaml

user: I need to execute a command in the pod
assistant: kubectl exec my-pod -- /bin/sh -c "your command here"`,
				},
				"modifies_resource": {
					Type: gollm.TypeString,
					Description: `Whether the command modifies a kubernetes resource.
Possible values:
- "yes" if the command modifies a resource
- "no" if the command does not modify a resource
- "unknown" if the command's effect on the resource is unknown`},
			},
		},
	}
}

func (t *Kubectl) Run(ctx context.Context, args map[string]any) (any, error) {
	kubeconfig := ctx.Value(KubeconfigKey).(string)
	workDir := ctx.Value(WorkDirKey).(string)

	// Add nil check for command
	commandVal, ok := args["command"]
	if !ok || commandVal == nil {
		return &ExecResult{Error: "kubectl command not provided or is nil"}, nil
	}

	command, ok := commandVal.(string)
	if !ok {
		return &ExecResult{Error: "kubectl command must be a string"}, nil
	}

	return runKubectlCommand(ctx, command, workDir, kubeconfig)
}

func runKubectlCommand(ctx context.Context, command, workDir, kubeconfig string) (*ExecResult, error) {
	// 🔐 安全验证
	validator := security.NewCommandValidator(security.GetConfigManager())
	if err := validator.ValidateCommand(command); err != nil {
		klog.Warningf("kubectl命令安全验证失败: %v", err)
		return &ExecResult{Command: command, Error: fmt.Sprintf("安全验证失败: %v", err)}, nil
	}

	// 🔍 审计日志
	auditor := security.NewAuditLogger(security.GetConfigManager())

	// Check for interactive commands before proceeding
	if isInteractive, err := IsInteractiveCommand(command); isInteractive {
		auditor.LogCommand(actorSubject(ctx), command, "rejected", false)
		return &ExecResult{Error: err.Error()}, nil
	}

	// >>> SSH 远程执行分支 <<<
	hostConfig, _ := ctx.Value(HostConfigKey).(*ssh.HostConfig)
	sshPool, _ := ctx.Value(SSHPoolKey).(*ssh.Pool)
	if hostConfig != nil && sshPool != nil {
		// 远程执行 kubectl 时，将 KUBECONFIG 环境变量拼接到命令前
		sshCommand := command
		if kubeconfig != "" {
			sshCommand = fmt.Sprintf("KUBECONFIG=%s %s", kubeconfig, command)
		}
		klog.V(2).Infof("[Kubectl] SSH远程执行: %s@%s:%d command=%s", hostConfig.Username, hostConfig.IP, hostConfig.Port, sshCommand)
		executor := ssh.NewExecutor(sshPool)
		sshResult := executor.Execute(ctx, hostConfig, &ssh.ExecOptions{
			Command: sshCommand,
			Timeout: defaultCommandTimeout,
		})
		if sshResult.ExitCode == 0 && sshResult.Error == "" {
			auditor.LogCommand(actorSubject(ctx), command, "success", true)
		} else {
			auditor.LogCommand(actorSubject(ctx), command, "failed", false)
		}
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
	cmd.Env = os.Environ()
	cmd.Dir = workDir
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

func (t *Kubectl) IsInteractive(args map[string]any) (bool, error) {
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

// CheckModifiesResource determines if the command modifies kubernetes resources
// This is used for permission checks before command execution
// Returns "yes", "no", or "unknown"
func (t *Kubectl) CheckModifiesResource(args map[string]any) string {
	command, ok := args["command"].(string)
	if !ok {
		return "unknown"
	}

	return kubectlModifiesResource(command)
}
