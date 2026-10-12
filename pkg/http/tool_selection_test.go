package http

import (
	"reflect"
	"testing"

	"github.com/st-lzh/kubelet-wuhrai/pkg/tools"
)

func TestRestrictToolsForBatchOnlyKeepsFanout(t *testing.T) {
	selected := tools.NewTools()
	selected.RegisterTool(&tools.BashTool{})
	selected.RegisterTool(tools.NewHostFanoutTool())

	restricted := restrictToolsForBatch(selected, true)
	if got, want := restricted.Names(), []string{tools.HostFanoutToolName}; !reflect.DeepEqual(got, want) {
		t.Fatalf("批量模式工具 = %v, 期望 %v", got, want)
	}
}

func TestRestrictToolsForBatchDisabledPreservesTools(t *testing.T) {
	selected := tools.NewTools()
	selected.RegisterTool(&tools.BashTool{})
	selected.RegisterTool(tools.NewHostFanoutTool())

	unrestricted := restrictToolsForBatch(selected, false)
	if got, want := unrestricted.Names(), []string{"bash"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("单机模式工具 = %v, 期望 %v", got, want)
	}
}

func TestShouldUseBatchMode(t *testing.T) {
	tests := []struct {
		name        string
		requested   bool
		targetCount int
		want        bool
	}{
		{name: "not requested", requested: false, targetCount: 5, want: false},
		{name: "empty target", requested: true, targetCount: 0, want: false},
		{name: "single target", requested: true, targetCount: 1, want: false},
		{name: "two targets", requested: true, targetCount: 2, want: true},
		{name: "many targets", requested: true, targetCount: 5, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := shouldUseBatchMode(tt.requested, tt.targetCount); got != tt.want {
				t.Fatalf("shouldUseBatchMode(%v, %d) = %v, want %v", tt.requested, tt.targetCount, got, tt.want)
			}
		})
	}
}
