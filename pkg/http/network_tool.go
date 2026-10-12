package http

import (
	"context"
	"fmt"
	"strings"

	"github.com/st-lzh/kubelet-wuhrai/gollm"
	"github.com/st-lzh/kubelet-wuhrai/pkg/network"
)

const networkDeviceToolName = "network_device_operation"

// networkDeviceTool 是 AI 对网络设备的唯一入口；allowedIDs 在请求创建时固化。
type networkDeviceTool struct {
	service    *network.Service
	allowedIDs []string
	actor      string
}

func newNetworkDeviceTool(service *network.Service, allowedIDs []string, actor string) *networkDeviceTool {
	return &networkDeviceTool{service: service, allowedIDs: append([]string(nil), allowedIDs...), actor: actor}
}
func (t *networkDeviceTool) Name() string { return networkDeviceToolName }
func (t *networkDeviceTool) Description() string {
	return "Operate only the network devices explicitly selected by the user. Use action=list first. inspect runs a persisted read-only inspection. plan creates a deterministic vendor-aware plan; mutating plans wait for human approval. execute only runs an already-approved plan. Never invent device IDs."
}
func (t *networkDeviceTool) FunctionDefinition() *gollm.FunctionDefinition {
	return &gollm.FunctionDefinition{Name: t.Name(), Description: t.Description(), Parameters: &gollm.Schema{Type: gollm.TypeObject, Properties: map[string]*gollm.Schema{
		"action":      {Type: gollm.TypeString, Description: "Required: list, inspect, plan, or execute."},
		"profile":     {Type: gollm.TypeString, Description: "For inspect: basic, routing, or full."},
		"title":       {Type: gollm.TypeString, Description: "For plan: concise change title."},
		"intent":      {Type: gollm.TypeString, Description: "For plan: user intent and expected outcome."},
		"operation":   {Type: gollm.TypeString, Description: "For vendor-aware plan: inspect_version, inspect_interfaces, inspect_routing, inspect_neighbors, backup_config, set_interface_description, shutdown_interface, no_shutdown_interface."},
		"interface":   {Type: gollm.TypeString, Description: "Interface name for interface operations."},
		"description": {Type: gollm.TypeString, Description: "New interface description."},
		"commands":    {Type: gollm.TypeArray, Items: &gollm.Schema{Type: gollm.TypeString}, Description: "Raw candidate CLI, one command per item. Prefer operation for mixed vendors."},
		"change_id":   {Type: gollm.TypeString, Description: "For execute: approved change ID returned by plan/list."},
	}, Required: []string{"action"}}}
}
func (t *networkDeviceTool) IsInteractive(map[string]any) (bool, error) { return false, nil }
func (t *networkDeviceTool) CheckModifiesResource(args map[string]any) string {
	action, _ := args["action"].(string)
	if strings.EqualFold(action, "execute") {
		return "yes"
	}
	return "no"
}

func stringSliceArg(v any) []string {
	raw, ok := v.([]any)
	if !ok {
		if typed, ok := v.([]string); ok {
			return typed
		}
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}

func (t *networkDeviceTool) Run(ctx context.Context, args map[string]any) (any, error) {
	if t.service == nil {
		return nil, fmt.Errorf("网络服务未初始化")
	}
	action, _ := args["action"].(string)
	action = strings.ToLower(strings.TrimSpace(action))
	actor := strings.TrimSpace(t.actor)
	if actor == "" {
		actor = "ai-assistant"
	}
	switch action {
	case "list":
		all := t.service.ListDevices(nil)
		allowed := map[string]bool{}
		for _, id := range t.allowedIDs {
			allowed[id] = true
		}
		out := make([]network.DeviceView, 0, len(t.allowedIDs))
		for _, d := range all {
			if allowed[d.ID] {
				out = append(out, d)
			}
		}
		return map[string]any{"count": len(out), "devices": out, "safety": "只读操作可直接执行；配置操作只能创建计划并等待人工审批"}, nil
	case "inspect":
		profile, _ := args["profile"].(string)
		if profile == "" {
			profile = "basic"
		}
		return t.service.RunInspection(ctx, "AI 助手巡检", profile, t.allowedIDs, "", actor)
	case "plan":
		title, _ := args["title"].(string)
		intent, _ := args["intent"].(string)
		operation, _ := args["operation"].(string)
		iface, _ := args["interface"].(string)
		description, _ := args["description"].(string)
		return t.service.CreatePlan(network.PlanInput{Title: title, Intent: intent, Operation: operation, Parameters: map[string]string{"interface": iface, "description": description}, DeviceIDs: t.allowedIDs, Commands: stringSliceArg(args["commands"])}, actor)
	case "execute":
		id, _ := args["change_id"].(string)
		if id == "" {
			return nil, fmt.Errorf("execute 需要 change_id")
		}
		var selected *network.ChangeRequest
		for _, c := range t.service.ListChanges() {
			if c.ID == id {
				copy := c
				selected = &copy
				break
			}
		}
		if selected == nil {
			return nil, fmt.Errorf("变更不存在")
		}
		allowed := map[string]bool{}
		for _, deviceID := range t.allowedIDs {
			allowed[deviceID] = true
		}
		for _, target := range selected.Targets {
			if !allowed[target.DeviceID] {
				return nil, fmt.Errorf("变更包含本次未选择设备 %s，拒绝执行", target.DeviceName)
			}
		}
		return t.service.ExecuteChange(ctx, id, actor)
	default:
		return nil, fmt.Errorf("未知 action %q，只支持 list|inspect|plan|execute", action)
	}
}
