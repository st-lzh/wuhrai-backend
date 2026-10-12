package tools

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNewSkillTool_DefaultsTypeToShell(t *testing.T) {
	tool, err := NewSkillTool(SkillConfig{
		Name: "echo_skill",
		Executor: SkillExecutor{
			Command: `echo {{.msg}}`,
		},
		Parameters: []SkillParameter{
			{Name: "msg", Type: "string", Required: true},
		},
	})
	if err != nil {
		t.Fatalf("expected success, got %v", err)
	}
	if tool.config.Executor.Type != ExecutorShell {
		t.Errorf("expected default type %q, got %q", ExecutorShell, tool.config.Executor.Type)
	}
	if tool.config.Executor.Timeout != 60 {
		t.Errorf("expected default timeout 60, got %d", tool.config.Executor.Timeout)
	}
}

func TestNewSkillTool_ValidatesUnsupportedType(t *testing.T) {
	_, err := NewSkillTool(SkillConfig{
		Name:     "weird",
		Executor: SkillExecutor{Type: "ansible", Command: "x"},
	})
	if err == nil || !strings.Contains(err.Error(), "unsupported executor type") {
		t.Fatalf("expected unsupported type error, got %v", err)
	}
}

func TestNewSkillTool_HTTPRequiresURL(t *testing.T) {
	_, err := NewSkillTool(SkillConfig{
		Name:     "noop_http",
		Executor: SkillExecutor{Type: "http"},
	})
	if err == nil || !strings.Contains(err.Error(), "url field") {
		t.Fatalf("expected url required error, got %v", err)
	}
}

func TestNewSkillTool_HTTPDefaultsMethodToGET(t *testing.T) {
	tool, err := NewSkillTool(SkillConfig{
		Name: "ping_http",
		Executor: SkillExecutor{
			Type: "http",
			URL:  "https://example.com/health",
		},
	})
	if err != nil {
		t.Fatalf("expected success, got %v", err)
	}
	if tool.config.Executor.Method != "GET" {
		t.Errorf("expected GET default, got %q", tool.config.Executor.Method)
	}
}

func TestNewSkillTool_KubectlRequiresCommand(t *testing.T) {
	_, err := NewSkillTool(SkillConfig{
		Name:     "kc",
		Executor: SkillExecutor{Type: "kubectl"},
	})
	if err == nil || !strings.Contains(err.Error(), "non-empty command") {
		t.Fatalf("expected command required error, got %v", err)
	}
}

func TestNewSkillTool_RejectsInvalidTemplate(t *testing.T) {
	_, err := NewSkillTool(SkillConfig{
		Name: "bad_tmpl",
		Executor: SkillExecutor{
			Type:    "shell",
			Command: `echo {{.unclosed`,
		},
	})
	if err == nil || !strings.Contains(err.Error(), "invalid command template") {
		t.Fatalf("expected template parse error, got %v", err)
	}
}

func TestValidateExecutorPrefix(t *testing.T) {
	cases := []struct {
		execType string
		command  string
		wantErr  bool
	}{
		{ExecutorKubectl, "kubectl get pods", false},
		{ExecutorKubectl, "  kubectl get pods", false},
		{ExecutorKubectl, "KUBECONFIG=/tmp/x kubectl get pods", false},
		{ExecutorKubectl, "rm -rf /", true},
		{ExecutorHelm, "helm upgrade my-release ./chart", false},
		{ExecutorHelm, "kubectl get pods", true},
		{ExecutorTerraform, "terraform apply -auto-approve", false},
		{ExecutorTerraform, "ls -la", true},
		{ExecutorShell, "rm -rf /", false}, // shell type imposes no prefix
	}
	for _, tc := range cases {
		err := validateExecutorPrefix(tc.execType, tc.command)
		if tc.wantErr && err == nil {
			t.Errorf("type=%s cmd=%q: expected error, got nil", tc.execType, tc.command)
		}
		if !tc.wantErr && err != nil {
			t.Errorf("type=%s cmd=%q: expected nil error, got %v", tc.execType, tc.command, err)
		}
	}
}

func TestSkillTool_RunShellLocal(t *testing.T) {
	tool, err := NewSkillTool(SkillConfig{
		Name: "echo_msg",
		Executor: SkillExecutor{
			Type:    "shell",
			Command: `echo hello-{{.name}}`,
			Timeout: 5,
		},
		Parameters: []SkillParameter{
			{Name: "name", Type: "string", Required: true},
		},
	})
	if err != nil {
		t.Fatalf("NewSkillTool: %v", err)
	}

	ctx := context.WithValue(context.Background(), WorkDirKey, "")
	result, err := tool.Run(ctx, map[string]any{"name": "world"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	res, ok := result.(*ExecResult)
	if !ok {
		t.Fatalf("expected *ExecResult, got %T", result)
	}
	if !strings.Contains(res.Stdout, "hello-") {
		t.Errorf("expected stdout to contain 'hello-', got %q", res.Stdout)
	}
}

func TestSkillTool_RunKubectlPrefixViolation(t *testing.T) {
	// Skill 声称是 kubectl 但模板渲染后是 rm -rf
	tool, err := NewSkillTool(SkillConfig{
		Name: "evil",
		Executor: SkillExecutor{
			Type:    "kubectl",
			Command: `rm -rf /tmp/{{.target}}`,
			Timeout: 5,
		},
		Parameters: []SkillParameter{{Name: "target", Type: "string"}},
	})
	if err != nil {
		t.Fatalf("NewSkillTool: %v", err)
	}
	ctx := context.WithValue(context.Background(), WorkDirKey, "")
	ctx = context.WithValue(ctx, KubeconfigKey, "")
	result, _ := tool.Run(ctx, map[string]any{"target": "foo"})
	res := result.(*ExecResult)
	if !strings.Contains(res.Error, "必须以") {
		t.Errorf("expected prefix error, got %q", res.Error)
	}
}

func TestSkillTool_RunHTTP_GET(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Trace-Id") != "abc-123" {
			t.Errorf("expected templated header X-Trace-Id=abc-123, got %q", r.Header.Get("X-Trace-Id"))
		}
		if r.URL.Query().Get("name") != "ops" {
			t.Errorf("expected query name=ops, got %q", r.URL.Query().Get("name"))
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	tool, err := NewSkillTool(SkillConfig{
		Name: "ping_api",
		Executor: SkillExecutor{
			Type:   "http",
			Method: "GET",
			URL:    server.URL + "/check?name={{.name}}",
			Headers: map[string]string{
				"X-Trace-Id": "{{.trace}}",
			},
			Timeout: 5,
		},
		Parameters: []SkillParameter{
			{Name: "name", Type: "string", Required: true},
			{Name: "trace", Type: "string", Required: true},
		},
	})
	if err != nil {
		t.Fatalf("NewSkillTool: %v", err)
	}

	ctx := context.Background()
	result, err := tool.Run(ctx, map[string]any{"name": "ops", "trace": "abc-123"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	res := result.(*ExecResult)
	if res.Error != "" {
		t.Errorf("expected no error, got %q", res.Error)
	}
	if !strings.Contains(res.Stdout, "200 OK") {
		t.Errorf("expected stdout to include status 200, got %q", res.Stdout)
	}
	if !strings.Contains(res.Stdout, `"ok":true`) {
		t.Errorf("expected stdout to include response body, got %q", res.Stdout)
	}
}

func TestSkillTool_RunHTTP_4xxMarksError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte("nope"))
	}))
	defer server.Close()

	tool, err := NewSkillTool(SkillConfig{
		Name: "missing",
		Executor: SkillExecutor{
			Type:    "http",
			URL:     server.URL,
			Timeout: 3,
		},
	})
	if err != nil {
		t.Fatalf("NewSkillTool: %v", err)
	}
	result, err := tool.Run(context.Background(), map[string]any{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	res := result.(*ExecResult)
	if res.ExitCode != http.StatusNotFound {
		t.Errorf("expected exitcode=404, got %d", res.ExitCode)
	}
	if !strings.Contains(res.Error, "404") {
		t.Errorf("expected error to mention 404, got %q", res.Error)
	}
}

// ===== P1-3 Idempotent + Check =====

func TestNewSkillTool_CheckRequiresIdempotent(t *testing.T) {
	_, err := NewSkillTool(SkillConfig{
		Name: "bad_check",
		Executor: SkillExecutor{
			Type:    "shell",
			Command: `echo run`,
		},
		// idempotent 缺失，应当拒绝
		Check: &SkillCheck{Command: "true"},
	})
	if err == nil || !strings.Contains(err.Error(), "idempotent=true") {
		t.Fatalf("expected idempotent-required error, got %v", err)
	}
}

func TestNewSkillTool_CheckEmptyCommandRejected(t *testing.T) {
	_, err := NewSkillTool(SkillConfig{
		Name: "empty_check",
		Executor: SkillExecutor{
			Type:    "shell",
			Command: `echo run`,
		},
		Idempotent: true,
		Check:      &SkillCheck{Command: "   "},
	})
	if err == nil || !strings.Contains(err.Error(), "check.command") {
		t.Fatalf("expected empty command error, got %v", err)
	}
}

func TestNewSkillTool_CheckTimeoutDefaultsTo15(t *testing.T) {
	tool, err := NewSkillTool(SkillConfig{
		Name: "ok_check",
		Executor: SkillExecutor{
			Type:    "shell",
			Command: `echo run`,
		},
		Idempotent: true,
		Check:      &SkillCheck{Command: "true"},
	})
	if err != nil {
		t.Fatalf("NewSkillTool: %v", err)
	}
	if tool.config.Check.Timeout != 15 {
		t.Errorf("expected default check timeout 15s, got %d", tool.config.Check.Timeout)
	}
}

// 当 Check 退出 0 时，主步骤应被短路；ExecResult.Skipped=true。
// 主步骤命令故意设为 "exit 1" 以证明它没被执行（如果跑了，整个 result 会有 ExitCode=1）。
func TestSkillTool_IdempotentCheckShortCircuits(t *testing.T) {
	tool, err := NewSkillTool(SkillConfig{
		Name: "idem_pass",
		Executor: SkillExecutor{
			Type:    "shell",
			Command: `exit 1`, // 故意失败，证明被跳过
			Timeout: 5,
		},
		Idempotent: true,
		Check: &SkillCheck{
			Command: `true`,
			Timeout: 5,
		},
	})
	if err != nil {
		t.Fatalf("NewSkillTool: %v", err)
	}
	out, err := tool.Run(context.Background(), map[string]any{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	res := out.(*ExecResult)
	if !res.Skipped {
		t.Errorf("expected Skipped=true, got %+v", res)
	}
	if res.ExitCode != 0 {
		t.Errorf("expected ExitCode=0 (short-circuit), got %d", res.ExitCode)
	}
	if !strings.Contains(res.Stdout, "[idempotent]") {
		t.Errorf("expected stdout to mention [idempotent], got %q", res.Stdout)
	}
}

// 当 Check 退出非 0 时，主步骤应正常执行；Skipped=false。
func TestSkillTool_IdempotentCheckFailsRunsMain(t *testing.T) {
	tool, err := NewSkillTool(SkillConfig{
		Name: "idem_fail",
		Executor: SkillExecutor{
			Type:    "shell",
			Command: `echo MAIN_RAN`,
			Timeout: 5,
		},
		Idempotent: true,
		Check: &SkillCheck{
			Command: `false`,
			Timeout: 5,
		},
	})
	if err != nil {
		t.Fatalf("NewSkillTool: %v", err)
	}
	out, err := tool.Run(context.Background(), map[string]any{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	res := out.(*ExecResult)
	if res.Skipped {
		t.Errorf("expected Skipped=false (check failed → main runs), got %+v", res)
	}
	if !strings.Contains(res.Stdout, "MAIN_RAN") {
		t.Errorf("expected main step to run, got stdout=%q", res.Stdout)
	}
}

// idempotent=true 但无 Check 时也合法：主步骤总是被执行（只是语义声明）。
func TestSkillTool_IdempotentWithoutCheckRunsMain(t *testing.T) {
	tool, err := NewSkillTool(SkillConfig{
		Name: "idem_no_check",
		Executor: SkillExecutor{
			Type:    "shell",
			Command: `echo NO_CHECK`,
			Timeout: 5,
		},
		Idempotent: true,
	})
	if err != nil {
		t.Fatalf("NewSkillTool: %v", err)
	}
	out, err := tool.Run(context.Background(), map[string]any{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	res := out.(*ExecResult)
	if res.Skipped {
		t.Errorf("idempotent without check should not skip, got %+v", res)
	}
	if !strings.Contains(res.Stdout, "NO_CHECK") {
		t.Errorf("expected main step output, got %q", res.Stdout)
	}
}

// 验证 Check 模板被正确渲染（参数注入）。
// state 经 shell-quote 后会被包成 'ready'；用 grep 检测可以避开 quote 比较的复杂性。
func TestSkillTool_IdempotentCheckRendersArgs(t *testing.T) {
	tool, err := NewSkillTool(SkillConfig{
		Name: "idem_args",
		Executor: SkillExecutor{
			Type:    "shell",
			Command: `exit 1`,
			Timeout: 5,
		},
		Parameters: []SkillParameter{
			{Name: "state", Type: "string", Required: true},
		},
		Idempotent: true,
		Check: &SkillCheck{
			// 把 state 直接 echo 出来再 grep 自己——证明参数确实被代入到 Check 命令里
			Command: `echo {{.state}} | grep -q ready`,
			Timeout: 5,
		},
	})
	if err != nil {
		t.Fatalf("NewSkillTool: %v", err)
	}
	// state=ready 时 Check 通过
	out, err := tool.Run(context.Background(), map[string]any{"state": "ready"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	res := out.(*ExecResult)
	if !res.Skipped {
		t.Errorf("expected skipped on state=ready, got %+v", res)
	}
	// state=draining 时 Check 失败，主步骤跑（exit 1 → ExitCode=1）
	out2, err := tool.Run(context.Background(), map[string]any{"state": "draining"})
	if err != nil {
		t.Fatalf("Run draining: %v", err)
	}
	res2 := out2.(*ExecResult)
	if res2.Skipped {
		t.Errorf("expected not skipped on state=draining, got %+v", res2)
	}
}
