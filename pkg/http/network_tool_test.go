package http

import (
	"context"
	"testing"

	"github.com/st-lzh/kubelet-wuhrai/pkg/network"
)

func TestNetworkDeviceToolScopesTargetsAndCreatesApproval(t *testing.T) {
	svc, err := network.NewService(t.TempDir(), nil)
	if err != nil { t.Fatal(err) }
	d1, err := svc.CreateDevice(context.Background(), network.DeviceInput{Name:"core-1",Type:"switch",Vendor:"huawei",Platform:"vrp",ManagementIP:"192.0.2.20",Username:"ops",Environment:"production"}, "seed")
	if err != nil { t.Fatal(err) }
	_, err = svc.CreateDevice(context.Background(), network.DeviceInput{Name:"core-2",Type:"switch",Vendor:"h3c",Platform:"comware",ManagementIP:"192.0.2.21",Username:"ops"}, "seed")
	if err != nil { t.Fatal(err) }
	tool := newNetworkDeviceTool(svc, []string{d1.ID}, "alice@example.com")
	listed, err := tool.Run(context.Background(), map[string]any{"action":"list"})
	if err != nil { t.Fatal(err) }
	if listed.(map[string]any)["count"].(int) != 1 { t.Fatalf("tool escaped selected scope: %+v", listed) }
	planned, err := tool.Run(context.Background(), map[string]any{"action":"plan","title":"关闭端口","intent":"维护","operation":"shutdown_interface","interface":"GE1/0/1"})
	if err != nil { t.Fatal(err) }
	change := planned.(network.ChangeRequest)
	if change.Status != "pending" || !change.RequiresApproval || len(change.Targets)!=1 { t.Fatalf("unexpected plan: %+v", change) }
	if tool.CheckModifiesResource(map[string]any{"action":"execute"}) != "yes" { t.Fatal("execute must be marked mutating") }
}
