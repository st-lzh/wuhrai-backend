package http

import (
	"github.com/st-lzh/kubelet-wuhrai/pkg/tools"
	"k8s.io/klog/v2"
)

// selectToolsBasedOnMode 根据isK8sMode参数选择合适的工具
func (s *Server) selectToolsBasedOnMode(isK8sMode *bool) tools.Tools {
	klog.V(1).Infof("🔧 [工具选择] 开始选择工具，isK8sMode=%v", isK8sMode)

	// 创建新的工具集合
	selectedTools := tools.NewTools()

	// 获取所有可用工具
	allTools := s.agentConfig.Tools.AllTools()
	klog.V(3).Infof("🔧 [工具选择] 可用工具总数: %d", len(allTools))
	for _, tool := range allTools {
		klog.V(4).Infof("   - 可用工具: %s", tool.Name())
	}

	// 如果没有指定模式，返回所有工具（默认行为）
	if isK8sMode == nil {
		klog.V(2).Infof("🔥 [工具选择] 未指定模式 - 使用所有工具（bash + kubectl）")
		klog.V(2).Infof("💡 [提示] 使用专门端点可明确指定工具模式:")
		klog.V(2).Infof("   • Linux模式: /api/linux/query 或 /api/linux/stream")
		klog.V(2).Infof("   • K8s模式: /api/k8s/query 或 /api/k8s/stream")
		for _, tool := range allTools {
			selectedTools.RegisterTool(tool)
			klog.V(4).Infof("✅ 注册工具: %s", tool.Name())
		}
		finalNames := selectedTools.Names()
		klog.V(2).Infof("🔥 [工具选择结果] 未指定模式 - 最终工具: %v", finalNames)
		return selectedTools
	}

	klog.V(2).Infof("🔥 [工具选择] 模式检测: isK8sMode=%v", *isK8sMode)

	if *isK8sMode {
		// K8s模式：只注册kubectl工具和其他非bash工具
		klog.V(2).Infof("🔥 [工具选择] K8s模式 - 只允许kubectl工具")
		for _, tool := range allTools {
			toolName := tool.Name()
			if toolName == "kubectl" {
				selectedTools.RegisterTool(tool)
				klog.V(3).Infof("✅ 注册K8s工具: %s", toolName)
			} else if toolName != "bash" {
				// 注册其他非bash工具（如自定义工具、MCP工具等）
				selectedTools.RegisterTool(tool)
				klog.V(3).Infof("✅ 注册其他工具: %s", toolName)
			} else {
				klog.V(3).Infof("❌ 跳过bash工具（K8s模式）")
			}
		}
	} else {
		// Linux模式：只注册bash工具和其他非kubectl工具
		klog.V(2).Infof("🔥 [工具选择] Linux模式 - 只允许bash工具")
		for _, tool := range allTools {
			toolName := tool.Name()
			if toolName == "bash" {
				selectedTools.RegisterTool(tool)
				klog.V(3).Infof("✅ 注册Linux工具: %s", toolName)
			} else if toolName != "kubectl" {
				// 注册其他非kubectl工具（如自定义工具、MCP工具等）
				selectedTools.RegisterTool(tool)
				klog.V(3).Infof("✅ 注册其他工具: %s", toolName)
			} else {
				klog.V(3).Infof("❌ 跳过kubectl工具（Linux模式）")
			}
		}
	}

	selectedToolNames := selectedTools.Names()
	klog.V(2).Infof("🔥 [工具选择结果] 模式: %s - 最终工具: %v",
		func() string {
			if *isK8sMode {
				return "Kubernetes集群模式"
			}
			return "Linux系统模式"
		}(), selectedToolNames)

	return selectedTools
}

// restrictToolsForBatch 按执行模式隔离工具面：批量会话只保留 fan-out，
// 单机会话则完全移除 fan-out。这样模型无法混用两条执行链路。
func restrictToolsForBatch(selected tools.Tools, enabled bool) tools.Tools {
	if !enabled {
		singleTools := tools.NewTools()
		for _, tool := range selected.AllTools() {
			if tool.Name() != tools.HostFanoutToolName {
				singleTools.RegisterTool(tool)
			}
		}
		return singleTools
	}

	batchTools := tools.NewTools()
	if fanout := selected.Lookup(tools.HostFanoutToolName); fanout != nil {
		batchTools.RegisterTool(fanout)
	} else {
		batchTools.RegisterTool(tools.NewHostFanoutTool())
	}
	return batchTools
}

// shouldUseBatchMode ensures that a single selected host always retains the
// ordinary single-host toolchain. Two distinct targets are the minimum for fan-out.
func shouldUseBatchMode(requested bool, targetCount int) bool {
	return requested && targetCount > 1
}
