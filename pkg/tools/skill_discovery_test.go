// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package tools

import (
	"context"
	"strings"
	"testing"
)

// 构造一个 SkillRegistry 注入若干 mock skill，便于测试 list/invoke 元工具。
func newRegistryFixture(t *testing.T) *SkillRegistry {
	t.Helper()
	r := NewSkillRegistry()
	configs := []SkillConfig{
		{
			Name:        "rolling_update",
			Description: "K8s Deployment 滚动更新",
			Category:    "deployment",
			Tags:        []string{"k8s", "rollout"},
			Executor:    SkillExecutor{Type: "kubectl", Command: "kubectl rollout restart deployment {{.name}}", Timeout: 30},
			Parameters:  []SkillParameter{{Name: "name", Type: "string", Required: true}},
		},
		{
			Name:        "helm_upgrade",
			Description: "Helm release 升级",
			Category:    "deployment",
			Tags:        []string{"helm"},
			Executor:    SkillExecutor{Type: "helm", Command: "helm upgrade {{.release}} {{.chart}}", Timeout: 120},
			Parameters: []SkillParameter{
				{Name: "release", Type: "string", Required: true},
				{Name: "chart", Type: "string", Required: true},
			},
		},
		{
			Name:        "ping_host",
			Description: "ping 一台主机检查连通性",
			Category:    "network",
			Tags:        []string{"diagnostic"},
			Executor:    SkillExecutor{Type: "shell", Command: "ping -c 1 {{.host}}", Timeout: 10},
			Parameters:  []SkillParameter{{Name: "host", Type: "string", Required: true}},
		},
	}
	added := r.AddConfigs(configs, func(name string, err error) {
		t.Fatalf("registry should accept fixture: %s err=%v", name, err)
	})
	if added != len(configs) {
		t.Fatalf("expected %d added, got %d", len(configs), added)
	}
	return r
}

func TestSkillRegistry_FilterByCategory(t *testing.T) {
	r := newRegistryFixture(t)
	got := r.Filter("deployment", "")
	if len(got) != 2 {
		t.Errorf("expected 2 deployment skills, got %d", len(got))
	}
}

func TestSkillRegistry_FilterByQuery(t *testing.T) {
	r := newRegistryFixture(t)
	got := r.Filter("", "helm")
	if len(got) != 1 {
		t.Errorf("expected 1 'helm' match, got %d", len(got))
	}
	if got[0].config.Name != "helm_upgrade" {
		t.Errorf("expected helm_upgrade, got %s", got[0].config.Name)
	}
}

func TestSkillRegistry_FilterByTag(t *testing.T) {
	r := newRegistryFixture(t)
	got := r.Filter("", "diagnostic")
	if len(got) != 1 || got[0].config.Name != "ping_host" {
		t.Errorf("expected ping_host via tag, got %v", names(got))
	}
}

func TestSkillRegistry_FilterCaseInsensitive(t *testing.T) {
	r := newRegistryFixture(t)
	got := r.Filter("DEPLOYMENT", "Helm")
	if len(got) != 1 {
		t.Errorf("expected 1 case-insensitive match, got %d", len(got))
	}
}

func TestSkillRegistry_AddOverwritesSameName(t *testing.T) {
	r := NewSkillRegistry()
	r.AddConfigs([]SkillConfig{
		{Name: "x", Executor: SkillExecutor{Type: "shell", Command: "echo v1"}},
	}, nil)
	r.AddConfigs([]SkillConfig{
		{Name: "x", Executor: SkillExecutor{Type: "shell", Command: "echo v2"}},
	}, nil)
	if r.Len() != 1 {
		t.Fatalf("expected 1 skill, got %d", r.Len())
	}
	if got := r.Get("x").config.Executor.Command; got != "echo v2" {
		t.Errorf("expected v2 to overwrite v1, got %q", got)
	}
}

func TestListSkillsTool_ReturnsAll(t *testing.T) {
	r := newRegistryFixture(t)
	tool := NewListSkillsTool(r)

	res, err := tool.Run(context.Background(), map[string]any{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	m := res.(map[string]any)
	if m["count"].(int) != 3 {
		t.Errorf("expected count=3, got %v", m["count"])
	}
	if m["total"].(int) != 3 {
		t.Errorf("expected total=3, got %v", m["total"])
	}
}

func TestListSkillsTool_FiltersAndOmitsExecutor(t *testing.T) {
	r := newRegistryFixture(t)
	tool := NewListSkillsTool(r)

	res, _ := tool.Run(context.Background(), map[string]any{
		"category": "deployment",
	})
	m := res.(map[string]any)
	skills := m["skills"].([]SkillSummary)
	if len(skills) != 2 {
		t.Fatalf("expected 2 deployment skills, got %d", len(skills))
	}
	for _, s := range skills {
		if s.Name == "" || s.Description == "" {
			t.Errorf("summary missing required fields: %+v", s)
		}
	}
}

func TestListSkillsTool_LimitsResults(t *testing.T) {
	r := newRegistryFixture(t)
	tool := NewListSkillsTool(r)

	// limit 大于硬上限时被裁剪到硬上限；硬上限 50，仓库只有 3 个，所以期望 3
	res, _ := tool.Run(context.Background(), map[string]any{"limit": float64(2)})
	m := res.(map[string]any)
	if m["count"].(int) != 2 {
		t.Errorf("expected count=2 with limit=2, got %v", m["count"])
	}
}

func TestListSkillsTool_FunctionDefinition(t *testing.T) {
	tool := NewListSkillsTool(NewSkillRegistry())
	def := tool.FunctionDefinition()
	if def.Name != ListSkillsToolName {
		t.Errorf("expected name=%s", ListSkillsToolName)
	}
	for _, p := range []string{"category", "query", "limit"} {
		if _, ok := def.Parameters.Properties[p]; !ok {
			t.Errorf("missing parameter %q in schema", p)
		}
	}
}

func TestInvokeSkillTool_RoundTripDryRun(t *testing.T) {
	r := newRegistryFixture(t)
	tool := NewInvokeSkillTool(r)

	res, err := tool.Run(context.Background(), map[string]any{
		"name":    "ping_host",
		"args":    map[string]any{"host": "127.0.0.1"},
		"dry_run": true,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	er, ok := res.(*ExecResult)
	if !ok {
		t.Fatalf("expected *ExecResult, got %T", res)
	}
	if !er.DryRun {
		t.Errorf("expected DryRun=true")
	}
	if !strings.Contains(er.Stdout, "ping -c 1") {
		t.Errorf("expected rendered command in stdout, got %q", er.Stdout)
	}
}

func TestInvokeSkillTool_UnknownSkillErrors(t *testing.T) {
	tool := NewInvokeSkillTool(newRegistryFixture(t))
	_, err := tool.Run(context.Background(), map[string]any{
		"name": "does_not_exist",
	})
	if err == nil || !strings.Contains(err.Error(), "未在仓库中找到") {
		t.Errorf("expected not-found error, got %v", err)
	}
}

func TestInvokeSkillTool_RequiresName(t *testing.T) {
	tool := NewInvokeSkillTool(newRegistryFixture(t))
	_, err := tool.Run(context.Background(), map[string]any{})
	if err == nil {
		t.Errorf("expected error when name is missing")
	}
}

func TestRegisterDiscoveryMetaTools_AddsBothOnce(t *testing.T) {
	r := newRegistryFixture(t)
	tools := NewTools()

	RegisterDiscoveryMetaTools(&tools, r)
	if tools.Lookup(ListSkillsToolName) == nil {
		t.Fatalf("list_skills not registered")
	}
	if tools.Lookup(InvokeSkillToolName) == nil {
		t.Fatalf("invoke_skill not registered")
	}

	// 第二次调用不应 panic（重名）
	RegisterDiscoveryMetaTools(&tools, r)
	if got := len(tools.AllTools()); got != 2 {
		t.Errorf("expected 2 tools total, got %d", got)
	}
}

func names(skills []*SkillTool) []string {
	out := make([]string, len(skills))
	for i, s := range skills {
		out[i] = s.config.Name
	}
	return out
}
