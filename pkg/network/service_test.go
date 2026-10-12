package network

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
)

func TestEmptyListsMarshalAsArrays(t *testing.T) {
	svc, err := NewService(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}

	values := map[string]any{
		"groups":      svc.ListGroups(),
		"changes":     svc.ListChanges(),
		"inspections": svc.ListInspections(),
		"alerts":      svc.ListAlerts(),
		"topology":    svc.ListTopology(),
		"audit":       svc.ListAudit(100),
	}
	for name, value := range values {
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatalf("marshal %s: %v", name, err)
		}
		if !bytes.Equal(encoded, []byte("[]")) {
			t.Fatalf("%s must marshal as [], got %s", name, encoded)
		}
	}
}

func TestStorePersistsDevicesAndPlans(t *testing.T) {
	dir := t.TempDir()
	svc, err := NewService(dir, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	device, err := svc.CreateDevice(context.Background(), DeviceInput{
		Name: "core-sw-01", Type: "switch", Vendor: "huawei", Platform: "vrp",
		ManagementIP: "192.0.2.10", Port: 22, Username: "ops", AuthType: "password",
		PasswordRef: "secret://env/TEST_NETWORK_PASSWORD", Environment: "production",
	}, "tester")
	if err != nil {
		t.Fatalf("CreateDevice: %v", err)
	}
	plan, err := svc.CreatePlan(PlanInput{Title: "查看版本", Intent: "查看版本", Operation: "inspect_version", DeviceIDs: []string{device.ID}}, "tester")
	if err != nil {
		t.Fatalf("CreatePlan: %v", err)
	}
	if plan.RequiresApproval || plan.Status != "approved" {
		t.Fatalf("read-only plan should auto approve: %+v", plan)
	}

	reloaded, err := NewService(dir, nil)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got := len(reloaded.ListDevices(nil)); got != 1 {
		t.Fatalf("devices after restart=%d", got)
	}
	stored, err := reloaded.deviceByID(device.ID)
	if err != nil || stored.PasswordRef != "secret://env/TEST_NETWORK_PASSWORD" {
		t.Fatalf("credential ref was not persisted safely: ref=%q err=%v", stored.PasswordRef, err)
	}
	view, err := reloaded.GetDevice(device.ID)
	if err != nil || view.PasswordRef != "" || !view.HasCredential {
		t.Fatalf("API view leaked or lost credential state: %+v err=%v", view, err)
	}
	if got := len(reloaded.ListChanges()); got != 1 {
		t.Fatalf("changes after restart=%d", got)
	}
}

func TestMutatingPlanRequiresApprovalAndReadOnlyDeviceBlocks(t *testing.T) {
	svc, err := NewService(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	d, err := svc.CreateDevice(context.Background(), DeviceInput{Name: "sw", Type: "switch", Vendor: "cisco", Platform: "ios", ManagementIP: "192.0.2.11", Username: "ops", ReadOnly: true}, "tester")
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.CreatePlan(PlanInput{Title: "关闭端口", Operation: "shutdown_interface", Parameters: map[string]string{"interface": "Gi0/1"}, DeviceIDs: []string{d.ID}}, "tester")
	if err == nil {
		t.Fatal("read-only device must reject mutating plan")
	}

	input := DeviceInput{Name: "sw", Type: "switch", Vendor: "cisco", Platform: "ios", ManagementIP: "192.0.2.11", Username: "ops", Environment: "production"}
	if _, err := svc.UpdateDevice(context.Background(), d.ID, input, "tester"); err != nil {
		t.Fatal(err)
	}
	plan, err := svc.CreatePlan(PlanInput{Title: "关闭端口", Operation: "shutdown_interface", Parameters: map[string]string{"interface": "Gi0/1"}, DeviceIDs: []string{d.ID}}, "tester")
	if err != nil {
		t.Fatal(err)
	}
	if !plan.RequiresApproval || plan.Status != "pending" || plan.RiskLevel != "high" {
		t.Fatalf("unexpected risk: %+v", plan)
	}
}

func TestVendorRenderingAndCommandValidation(t *testing.T) {
	huawei := Device{Vendor: "huawei"}
	commands, verify, err := RenderOperation(huawei, "set_interface_description", map[string]string{"interface": "GE1/0/1", "description": "uplink"})
	if err != nil {
		t.Fatal(err)
	}
	if commands[0] != "system-view" || verify[0] != "display interface GE1/0/1" {
		t.Fatalf("unexpected huawei commands: %v verify=%v", commands, verify)
	}
	if err := ValidateCommands([]string{"show version\nreboot"}); err == nil {
		t.Fatal("newline command must be rejected")
	}
	if ReadOnlyCommand("configure terminal") {
		t.Fatal("configuration command cannot be read-only")
	}
}
