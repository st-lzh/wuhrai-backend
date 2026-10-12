// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package tools

import (
	"strings"
	"testing"
)

func TestValidateSkillSchema_Pass(t *testing.T) {
	cfg := SkillConfig{
		Name:        "demo",
		Description: "x",
		Executor: SkillExecutor{
			Type:    ExecutorShell,
			Command: "echo hi",
		},
	}
	if err := validateSkillSchema(cfg, "demo.yaml"); err != nil {
		t.Errorf("valid skill should pass: %v", err)
	}
}

func TestValidateSkillSchema_MissingName(t *testing.T) {
	cfg := SkillConfig{
		Description: "x",
		Executor:    SkillExecutor{Type: ExecutorShell, Command: "echo hi"},
	}
	err := validateSkillSchema(cfg, "x.yaml")
	if err == nil || !strings.Contains(err.Error(), "name") {
		t.Errorf("expected missing name error; got %v", err)
	}
}

func TestValidateSkillSchema_MissingDescription(t *testing.T) {
	cfg := SkillConfig{
		Name:     "x",
		Executor: SkillExecutor{Type: ExecutorShell, Command: "echo hi"},
	}
	err := validateSkillSchema(cfg, "x.yaml")
	if err == nil || !strings.Contains(err.Error(), "description") {
		t.Errorf("expected missing description error; got %v", err)
	}
}

func TestValidateSkillSchema_UnknownExecutorType(t *testing.T) {
	cfg := SkillConfig{
		Name: "x", Description: "x",
		Executor: SkillExecutor{Type: "wormhole", Command: "..."},
	}
	err := validateSkillSchema(cfg, "x.yaml")
	if err == nil || !strings.Contains(err.Error(), "executor.type") {
		t.Errorf("expected unknown executor type error; got %v", err)
	}
}

func TestValidateSkillSchema_HTTPRequiresURL(t *testing.T) {
	cfg := SkillConfig{
		Name: "x", Description: "x",
		Executor: SkillExecutor{Type: ExecutorHTTP, Method: "GET"},
	}
	err := validateSkillSchema(cfg, "x.yaml")
	if err == nil || !strings.Contains(err.Error(), "executor.url") {
		t.Errorf("expected http url required; got %v", err)
	}
}

func TestValidateSkillSchema_ShellRequiresCommand(t *testing.T) {
	cfg := SkillConfig{
		Name: "x", Description: "x",
		Executor: SkillExecutor{Type: ExecutorShell},
	}
	err := validateSkillSchema(cfg, "x.yaml")
	if err == nil || !strings.Contains(err.Error(), "executor.command") {
		t.Errorf("expected command required; got %v", err)
	}
}

func TestValidateSkillSchema_DuplicateParameter(t *testing.T) {
	cfg := SkillConfig{
		Name: "x", Description: "x",
		Parameters: []SkillParameter{
			{Name: "p", Type: "string"},
			{Name: "p", Type: "integer"},
		},
		Executor: SkillExecutor{Type: ExecutorShell, Command: "echo {{.p}}"},
	}
	err := validateSkillSchema(cfg, "x.yaml")
	if err == nil || !strings.Contains(err.Error(), "重复") {
		t.Errorf("expected duplicate param error; got %v", err)
	}
}

func TestValidateSkillSchema_BadApprovalPolicy(t *testing.T) {
	cfg := SkillConfig{
		Name: "x", Description: "x",
		ApprovalPolicy: "maybe",
		Executor:       SkillExecutor{Type: ExecutorShell, Command: "echo hi"},
	}
	err := validateSkillSchema(cfg, "x.yaml")
	if err == nil || !strings.Contains(err.Error(), "approvalPolicy") {
		t.Errorf("expected approval policy error; got %v", err)
	}
}

func TestValidateSkillSchema_DuplicateEnv(t *testing.T) {
	cfg := SkillConfig{
		Name: "x", Description: "x",
		Executor: SkillExecutor{
			Type: ExecutorShell, Command: "echo hi",
			Env: []SkillEnv{
				{Name: "A", Value: "1"},
				{Name: "A", Value: "2"},
			},
		},
	}
	err := validateSkillSchema(cfg, "x.yaml")
	if err == nil || !strings.Contains(err.Error(), "env") {
		t.Errorf("expected dup env error; got %v", err)
	}
}

func TestValidateSkillSchema_AllBuiltinsPass(t *testing.T) {
	for _, s := range BuiltinSkills {
		if err := validateSkillSchema(s, "builtin"); err != nil {
			t.Errorf("builtin skill %s failed schema validation: %v", s.Name, err)
		}
	}
}
