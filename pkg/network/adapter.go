package network

import (
	"fmt"
	"sort"
	"strings"
)

// NormalizeVendor 统一前端和历史数据中的厂商写法。
func NormalizeVendor(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	switch v {
	case "cisco", "huawei", "h3c", "juniper", "arista", "ruijie", "maipu", "fortinet", "paloalto":
		return v
	default:
		return "other"
	}
}

// ReadOnlyCommand 判断命令是否属于允许自动运行的只读集合。
// 未识别命令一律按变更处理，避免把厂商特殊配置命令误判为只读。
func ReadOnlyCommand(command string) bool {
	c := strings.ToLower(strings.TrimSpace(command))
	if c == "" || strings.ContainsAny(c, "\r\n") {
		return false
	}
	for _, prefix := range []string{"show ", "display ", "get ", "ping ", "traceroute ", "tracert ", "diagnose "} {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

// ValidateCommands 拒绝换行、控制字符和无边界的超长命令。
func ValidateCommands(commands []string) error {
	if len(commands) == 0 {
		return fmt.Errorf("命令列表不能为空")
	}
	if len(commands) > 100 {
		return fmt.Errorf("单台设备一次最多 100 条命令")
	}
	for i, command := range commands {
		c := strings.TrimSpace(command)
		if c == "" {
			return fmt.Errorf("第 %d 条命令为空", i+1)
		}
		if len(c) > 1000 || strings.ContainsAny(c, "\r\n\x00") {
			return fmt.Errorf("第 %d 条命令含换行、控制字符或过长", i+1)
		}
	}
	return nil
}

// RenderOperation 把同一结构化操作翻译为不同厂商的确定性命令。
func RenderOperation(d Device, operation string, params map[string]string) ([]string, []string, error) {
	vendor := NormalizeVendor(d.Vendor)
	op := strings.ToLower(strings.TrimSpace(operation))
	interfaceName := strings.TrimSpace(params["interface"])
	description := strings.TrimSpace(params["description"])

	switch op {
	case "inspect_version":
		return []string{showCommand(vendor, "version")}, nil, nil
	case "inspect_interfaces":
		return []string{showCommand(vendor, "interfaces")}, nil, nil
	case "inspect_routing":
		return []string{showCommand(vendor, "routing")}, nil, nil
	case "inspect_neighbors":
		return []string{showCommand(vendor, "neighbors")}, nil, nil
	case "backup_config":
		return []string{runningConfigCommand(vendor)}, nil, nil
	case "set_interface_description":
		if interfaceName == "" || description == "" {
			return nil, nil, fmt.Errorf("接口描述变更需要 interface 和 description")
		}
		if strings.ContainsAny(interfaceName+description, "\r\n") {
			return nil, nil, fmt.Errorf("接口或描述含非法换行")
		}
		commands := configCommands(vendor, interfaceName, "description "+description)
		return commands, []string{interfaceVerifyCommand(vendor, interfaceName)}, nil
	case "shutdown_interface", "no_shutdown_interface":
		if interfaceName == "" {
			return nil, nil, fmt.Errorf("端口状态变更需要 interface")
		}
		action := "shutdown"
		if op == "no_shutdown_interface" {
			if vendor == "huawei" || vendor == "h3c" || vendor == "ruijie" || vendor == "maipu" {
				action = "undo shutdown"
			} else {
				action = "no shutdown"
			}
		}
		return configCommands(vendor, interfaceName, action), []string{interfaceVerifyCommand(vendor, interfaceName)}, nil
	default:
		return nil, nil, fmt.Errorf("不支持的结构化操作: %s", operation)
	}
}

func showCommand(vendor, what string) string {
	if vendor == "huawei" || vendor == "h3c" || vendor == "ruijie" || vendor == "maipu" {
		switch what {
		case "interfaces":
			return "display interface brief"
		case "routing":
			return "display ip routing-table"
		case "neighbors":
			return "display lldp neighbor brief"
		default:
			return "display version"
		}
	}
	switch what {
	case "interfaces":
		return "show ip interface brief"
	case "routing":
		return "show ip route"
	case "neighbors":
		return "show lldp neighbors"
	default:
		return "show version"
	}
}

func runningConfigCommand(vendor string) string {
	if vendor == "huawei" || vendor == "h3c" || vendor == "ruijie" || vendor == "maipu" {
		return "display current-configuration"
	}
	if vendor == "juniper" {
		return "show configuration | display set"
	}
	return "show running-config"
}

func configCommands(vendor, interfaceName, action string) []string {
	if vendor == "huawei" || vendor == "h3c" || vendor == "ruijie" || vendor == "maipu" {
		return []string{"system-view", "interface " + interfaceName, action, "quit", "quit"}
	}
	return []string{"configure terminal", "interface " + interfaceName, action, "end"}
}

func interfaceVerifyCommand(vendor, interfaceName string) string {
	if vendor == "huawei" || vendor == "h3c" || vendor == "ruijie" || vendor == "maipu" {
		return "display interface " + interfaceName
	}
	return "show interface " + interfaceName
}

// RiskForPlan 给出稳定、可审计的风险分级；模型不能自行降低风险。
func RiskForPlan(devices []Device, commandsByDevice map[string][]string) (string, []string, bool) {
	level := "low"
	reasons := []string{}
	mutating := false
	for _, d := range devices {
		for _, command := range commandsByDevice[d.ID] {
			if !ReadOnlyCommand(command) {
				mutating = true
				level = "medium"
				break
			}
		}
		if d.Environment == "production" && mutating {
			level = "high"
			reasons = append(reasons, "包含生产设备配置变更")
		}
		if strings.EqualFold(d.Type, "firewall") && mutating {
			level = "critical"
			reasons = append(reasons, "包含防火墙配置变更")
		}
	}
	if len(devices) > 1 && mutating {
		if level == "medium" {
			level = "high"
		}
		reasons = append(reasons, "包含多设备批量变更，必须分批执行")
	}
	if mutating && len(reasons) == 0 {
		reasons = append(reasons, "命令将修改设备运行状态或配置")
	}
	sort.Strings(reasons)
	return level, reasons, mutating
}

// InspectionCommands 返回实际巡检命令；不同厂商由适配器翻译。
func InspectionCommands(d Device, profile string) ([]string, error) {
	var operations []string
	switch strings.ToLower(profile) {
	case "basic", "基础巡检", "":
		operations = []string{"inspect_version", "inspect_interfaces"}
	case "routing", "路由巡检":
		operations = []string{"inspect_routing", "inspect_neighbors"}
	case "full", "全面巡检":
		operations = []string{"inspect_version", "inspect_interfaces", "inspect_routing", "inspect_neighbors"}
	default:
		return nil, fmt.Errorf("未知巡检模板: %s", profile)
	}
	commands := make([]string, 0, len(operations))
	for _, op := range operations {
		cmds, _, _ := RenderOperation(d, op, nil)
		commands = append(commands, cmds...)
	}
	return commands, nil
}

// RunningConfigCommand 返回厂商对应的运行配置采集命令。
func RunningConfigCommand(d Device) string { return runningConfigCommand(NormalizeVendor(d.Vendor)) }
