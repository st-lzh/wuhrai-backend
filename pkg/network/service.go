package network

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"sort"
	"strings"
	"time"

	"github.com/st-lzh/kubelet-wuhrai/pkg/secrets"
	sshpkg "github.com/st-lzh/kubelet-wuhrai/pkg/ssh"
)

type secretWriter interface {
	Put(context.Context, string, string) error
}

// Service 组合持久化、凭据和 CLI Runner，提供给 HTTP 层使用。
type Service struct {
	store  *Store
	runner *Runner
}

// NewService 初始化网络服务；数据目录不可写或状态损坏时直接失败。
func NewService(dir string, pool *sshpkg.Pool) (*Service, error) {
	store, err := NewStore(dir)
	if err != nil {
		return nil, err
	}
	if pool == nil {
		pool = sshpkg.NewPool(sshpkg.DefaultPoolConfig())
	}
	return &Service{store: store, runner: NewRunner(pool)}, nil
}

// DeviceInput 是设备新增/更新载荷。Password 仅在请求内存中短暂存在，不会进入状态文件。
type DeviceInput struct {
	Name             string             `json:"name"`
	DisplayName      string             `json:"displayName"`
	Type             string             `json:"type"`
	Vendor           string             `json:"vendor"`
	Platform         string             `json:"platform"`
	Model            string             `json:"model"`
	OSVersion        string             `json:"osVersion"`
	ManagementIP     string             `json:"managementIp"`
	Port             int                `json:"port"`
	Username         string             `json:"username"`
	AuthType         string             `json:"authType"`
	Password         string             `json:"password"`
	PasswordRef      string             `json:"passwordRef"`
	KeyRef           string             `json:"keyRef"`
	GroupID          string             `json:"groupId"`
	Tags             []string           `json:"tags"`
	Location         string             `json:"location"`
	Environment      string             `json:"environment"`
	ReadOnly         bool               `json:"readOnly"`
	ConnectionMethod string             `json:"connectionMethod"`
	Description      string             `json:"description"`
	Capabilities     DeviceCapabilities `json:"capabilities"`
}

func actorName(actor string) string {
	if strings.TrimSpace(actor) == "" {
		return "unknown"
	}
	return strings.TrimSpace(actor)
}

func (s *Service) audit(actor, action, resource, resourceID string, success bool, details map[string]any) {
	_ = s.store.mutate(func(st *persistedState) error {
		st.Audit = append(st.Audit, AuditEntry{ID: newID("audit"), Actor: actorName(actor), Action: action, Resource: resource, ResourceID: resourceID, Success: success, Details: details, CreatedAt: time.Now()})
		if len(st.Audit) > 10000 {
			st.Audit = st.Audit[len(st.Audit)-10000:]
		}
		return nil
	})
}

func validateDeviceInput(in DeviceInput) error {
	if strings.TrimSpace(in.Name) == "" || strings.TrimSpace(in.ManagementIP) == "" || strings.TrimSpace(in.Username) == "" {
		return fmt.Errorf("名称、管理 IP 和用户名不能为空")
	}
	if net.ParseIP(strings.TrimSpace(in.ManagementIP)) == nil {
		return fmt.Errorf("管理 IP 格式无效")
	}
	if in.Port < 0 || in.Port > 65535 {
		return fmt.Errorf("SSH 端口必须在 1..65535")
	}
	if in.AuthType != "" && in.AuthType != "password" && in.AuthType != "key" {
		return fmt.Errorf("认证方式只支持 password 或 key")
	}
	return nil
}

func persistPassword(ctx context.Context, deviceID string, plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	backend := secrets.Default().Backend("local")
	writer, ok := backend.(secretWriter)
	if !ok {
		return "", fmt.Errorf("local secret backend 不支持写入")
	}
	name := "network-device-" + deviceID + "-password"
	if err := writer.Put(ctx, name, plaintext); err != nil {
		return "", fmt.Errorf("加密保存设备密码失败: %w", err)
	}
	return "secret://local/" + name, nil
}

// ListDevices 返回共享团队库存的脱敏视图，支持 q/groupId/type/vendor/status 查询。
func (s *Service) ListDevices(filters map[string]string) []DeviceView {
	state := s.store.snapshot()
	out := make([]DeviceView, 0, len(state.Devices))
	q := strings.ToLower(filters["q"])
	for _, d := range state.Devices {
		if filters["groupId"] != "" && d.GroupID != filters["groupId"] {
			continue
		}
		if filters["type"] != "" && !strings.EqualFold(d.Type, filters["type"]) {
			continue
		}
		if filters["vendor"] != "" && !strings.EqualFold(d.Vendor, filters["vendor"]) {
			continue
		}
		if filters["status"] != "" && !strings.EqualFold(d.Status, filters["status"]) {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(d.Name+" "+d.DisplayName+" "+d.ManagementIP+" "+strings.Join(d.Tags, " ")), q) {
			continue
		}
		out = append(out, d.View())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// CreateDevice 加密凭据并持久化设备；重复 IP 或名称会被拒绝。
func (s *Service) CreateDevice(ctx context.Context, in DeviceInput, actor string) (DeviceView, error) {
	if err := validateDeviceInput(in); err != nil {
		return DeviceView{}, err
	}
	id := newID("dev")
	passRef := strings.TrimSpace(in.PasswordRef)
	if in.Password != "" {
		var err error
		passRef, err = persistPassword(ctx, id, in.Password)
		if err != nil {
			return DeviceView{}, err
		}
	}
	if passRef != "" && !secrets.IsURI(passRef) {
		return DeviceView{}, fmt.Errorf("passwordRef 必须使用 secret:// URI")
	}
	if in.KeyRef != "" && !secrets.IsURI(in.KeyRef) {
		return DeviceView{}, fmt.Errorf("keyRef 必须使用 secret:// URI")
	}
	now := time.Now()
	port := in.Port
	if port == 0 {
		port = 22
	}
	auth := in.AuthType
	if auth == "" {
		auth = "password"
	}
	method := in.ConnectionMethod
	if method == "" {
		method = "ssh"
	}
	d := Device{ID: id, Name: strings.TrimSpace(in.Name), DisplayName: strings.TrimSpace(in.DisplayName), Type: strings.ToLower(in.Type), Vendor: NormalizeVendor(in.Vendor), Platform: strings.TrimSpace(in.Platform), Model: in.Model, OSVersion: in.OSVersion, ManagementIP: strings.TrimSpace(in.ManagementIP), Port: port, Username: strings.TrimSpace(in.Username), AuthType: auth, PasswordRef: passRef, KeyRef: strings.TrimSpace(in.KeyRef), GroupID: in.GroupID, Tags: in.Tags, Location: in.Location, Environment: strings.ToLower(in.Environment), Status: "unknown", ReadOnly: in.ReadOnly, Capabilities: in.Capabilities, ConnectionMethod: method, Description: in.Description, CreatedAt: now, UpdatedAt: now, CreatedBy: actorName(actor), UpdatedBy: actorName(actor)}
	if !d.Capabilities.SSH && method == "ssh" {
		d.Capabilities.SSH = true
	}
	err := s.store.mutate(func(st *persistedState) error {
		for _, x := range st.Devices {
			if strings.EqualFold(x.Name, d.Name) || x.ManagementIP == d.ManagementIP {
				return fmt.Errorf("设备名称或管理 IP 已存在")
			}
		}
		st.Devices = append(st.Devices, d)
		return nil
	})
	if err != nil {
		return DeviceView{}, err
	}
	s.audit(actor, "create", "device", id, true, map[string]any{"name": d.Name, "ip": d.ManagementIP})
	return d.View(), nil
}

func (s *Service) deviceByID(id string) (Device, error) {
	for _, d := range s.store.snapshot().Devices {
		if d.ID == id {
			return d, nil
		}
	}
	return Device{}, fmt.Errorf("设备不存在: %s", id)
}

// GetDevice 返回单台设备的脱敏视图。
func (s *Service) GetDevice(id string) (DeviceView, error) {
	d, err := s.deviceByID(id)
	if err != nil {
		return DeviceView{}, err
	}
	return d.View(), nil
}

// UpdateDevice 更新设备元数据；密码留空表示保持不变。
func (s *Service) UpdateDevice(ctx context.Context, id string, in DeviceInput, actor string) (DeviceView, error) {
	if err := validateDeviceInput(in); err != nil {
		return DeviceView{}, err
	}
	var updated Device
	err := s.store.mutate(func(st *persistedState) error {
		idx := -1
		for i := range st.Devices {
			if st.Devices[i].ID == id {
				idx = i
			} else if strings.EqualFold(st.Devices[i].Name, in.Name) || st.Devices[i].ManagementIP == in.ManagementIP {
				return fmt.Errorf("设备名称或管理 IP 已存在")
			}
		}
		if idx < 0 {
			return fmt.Errorf("设备不存在")
		}
		d := st.Devices[idx]
		d.Name = strings.TrimSpace(in.Name)
		d.DisplayName = in.DisplayName
		d.Type = strings.ToLower(in.Type)
		d.Vendor = NormalizeVendor(in.Vendor)
		d.Platform = in.Platform
		d.Model = in.Model
		d.OSVersion = in.OSVersion
		d.ManagementIP = strings.TrimSpace(in.ManagementIP)
		if in.Port > 0 {
			d.Port = in.Port
		}
		d.Username = strings.TrimSpace(in.Username)
		if in.AuthType != "" {
			d.AuthType = in.AuthType
		}
		if in.PasswordRef != "" {
			if !secrets.IsURI(in.PasswordRef) {
				return fmt.Errorf("passwordRef 必须使用 secret:// URI")
			}
			d.PasswordRef = in.PasswordRef
		}
		if in.Password != "" {
			ref, err := persistPassword(ctx, id, in.Password)
			if err != nil {
				return err
			}
			d.PasswordRef = ref
		}
		if in.KeyRef != "" {
			if !secrets.IsURI(in.KeyRef) {
				return fmt.Errorf("keyRef 必须使用 secret:// URI")
			}
			d.KeyRef = in.KeyRef
		}
		d.GroupID = in.GroupID
		d.Tags = in.Tags
		d.Location = in.Location
		d.Environment = strings.ToLower(in.Environment)
		d.ReadOnly = in.ReadOnly
		d.ConnectionMethod = in.ConnectionMethod
		d.Capabilities = in.Capabilities
		d.Description = in.Description
		d.UpdatedAt = time.Now()
		d.UpdatedBy = actorName(actor)
		st.Devices[idx] = d
		updated = d
		return nil
	})
	if err != nil {
		return DeviceView{}, err
	}
	s.audit(actor, "update", "device", id, true, nil)
	return updated.View(), nil
}

func (s *Service) DeleteDevice(id, actor string) error {
	err := s.store.mutate(func(st *persistedState) error {
		for _, c := range st.Changes {
			if c.Status == "pending" || c.Status == "approved" || c.Status == "running" {
				for _, t := range c.Targets {
					if t.DeviceID == id {
						return fmt.Errorf("设备存在未完成变更，不能删除")
					}
				}
			}
		}
		idx := -1
		for i, d := range st.Devices {
			if d.ID == id {
				idx = i
				break
			}
		}
		if idx < 0 {
			return fmt.Errorf("设备不存在")
		}
		st.Devices = append(st.Devices[:idx], st.Devices[idx+1:]...)
		return nil
	})
	if err == nil {
		s.audit(actor, "delete", "device", id, true, nil)
	}
	return err
}

// TestDeviceConnection 真实登录设备并执行版本查询，结果会更新在线状态。
func (s *Service) TestDeviceConnection(ctx context.Context, id, actor string) (CommandResult, error) {
	d, err := s.deviceByID(id)
	if err != nil {
		return CommandResult{}, err
	}
	cmds, _, _ := RenderOperation(d, "inspect_version", nil)
	result := s.runner.Execute(ctx, d, cmds, 30*time.Second)
	now := time.Now()
	_ = s.store.mutate(func(st *persistedState) error {
		for i := range st.Devices {
			if st.Devices[i].ID == id {
				st.Devices[i].LastConnectedAt = &now
				st.Devices[i].UpdatedAt = now
				if result.Error == "" {
					st.Devices[i].Status = "online"
					st.Devices[i].LastError = ""
				} else {
					st.Devices[i].Status = "offline"
					st.Devices[i].LastError = result.Error
				}
				break
			}
		}
		return nil
	})
	s.audit(actor, "test_connection", "device", id, result.Error == "", map[string]any{"durationMs": result.DurationMS})
	return result, nil
}

// ListGroups 返回设备分组。
func (s *Service) ListGroups() []Group {
	return append([]Group{}, s.store.snapshot().Groups...)
}
func (s *Service) CreateGroup(g Group, actor string) (Group, error) {
	if strings.TrimSpace(g.Name) == "" {
		return Group{}, fmt.Errorf("分组名称不能为空")
	}
	g.ID = newID("group")
	g.CreatedAt = time.Now()
	g.UpdatedAt = g.CreatedAt
	err := s.store.mutate(func(st *persistedState) error {
		for _, x := range st.Groups {
			if strings.EqualFold(x.Name, g.Name) {
				return fmt.Errorf("分组名称已存在")
			}
		}
		st.Groups = append(st.Groups, g)
		return nil
	})
	if err == nil {
		s.audit(actor, "create", "group", g.ID, true, nil)
	}
	return g, err
}
func (s *Service) UpdateGroup(id string, g Group, actor string) (Group, error) {
	g.ID = id
	g.UpdatedAt = time.Now()
	err := s.store.mutate(func(st *persistedState) error {
		for i, x := range st.Groups {
			if x.ID == id {
				g.CreatedAt = x.CreatedAt
				st.Groups[i] = g
				return nil
			}
		}
		return fmt.Errorf("分组不存在")
	})
	if err == nil {
		s.audit(actor, "update", "group", id, true, nil)
	}
	return g, err
}
func (s *Service) DeleteGroup(id, actor string) error {
	err := s.store.mutate(func(st *persistedState) error {
		for i, x := range st.Groups {
			if x.ID == id {
				st.Groups = append(st.Groups[:i], st.Groups[i+1:]...)
				for j := range st.Devices {
					if st.Devices[j].GroupID == id {
						st.Devices[j].GroupID = ""
					}
				}
				return nil
			}
		}
		return fmt.Errorf("分组不存在")
	})
	if err == nil {
		s.audit(actor, "delete", "group", id, true, nil)
	}
	return err
}

// CaptureConfig 采集并持久化非空运行配置。
func (s *Service) CaptureConfig(ctx context.Context, deviceID, reason, actor string) (ConfigSnapshot, error) {
	d, err := s.deviceByID(deviceID)
	if err != nil {
		return ConfigSnapshot{}, err
	}
	r := s.runner.Execute(ctx, d, []string{RunningConfigCommand(d)}, 90*time.Second)
	if r.Error != "" {
		return ConfigSnapshot{}, fmt.Errorf("采集配置失败: %s", r.Error)
	}
	if strings.TrimSpace(r.Output) == "" {
		return ConfigSnapshot{}, fmt.Errorf("设备返回空配置，未创建快照")
	}
	sum := sha256.Sum256([]byte(r.Output))
	snap := ConfigSnapshot{ID: newID("snap"), DeviceID: d.ID, DeviceName: d.Name, Content: r.Output, ContentHash: hex.EncodeToString(sum[:]), Source: "running", Reason: reason, CapturedBy: actorName(actor), CreatedAt: time.Now()}
	err = s.store.mutate(func(st *persistedState) error {
		v := 0
		for _, x := range st.Snapshots {
			if x.DeviceID == d.ID && x.Version > v {
				v = x.Version
			}
		}
		snap.Version = v + 1
		st.Snapshots = append(st.Snapshots, snap)
		return nil
	})
	if err == nil {
		s.audit(actor, "capture_config", "device", deviceID, true, map[string]any{"snapshotId": snap.ID})
	}
	return snap, err
}
func (s *Service) ListSnapshots(deviceID string) []ConfigSnapshot {
	state := s.store.snapshot()
	out := []ConfigSnapshot{}
	for _, x := range state.Snapshots {
		if deviceID == "" || x.DeviceID == deviceID {
			out = append(out, x)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

// PlanInput 是 AI 或人工创建变更计划时允许提交的结构化载荷。
type PlanInput struct {
	Title            string              `json:"title"`
	Intent           string              `json:"intent"`
	Operation        string              `json:"operation"`
	Parameters       map[string]string   `json:"parameters"`
	DeviceIDs        []string            `json:"deviceIds"`
	GroupID          string              `json:"groupId"`
	Commands         []string            `json:"commands"`
	CommandsByVendor map[string][]string `json:"commandsByVendor"`
}

func (s *Service) resolveTargets(ids []string, groupID string) ([]Device, error) {
	state := s.store.snapshot()
	set := map[string]bool{}
	for _, id := range ids {
		set[id] = true
	}
	out := []Device{}
	for _, d := range state.Devices {
		if set[d.ID] || (groupID != "" && d.GroupID == groupID) {
			out = append(out, d)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("没有匹配到设备")
	}
	return out, nil
}

// CreatePlan 一次解析所有目标，按厂商渲染命令并固化到审批记录，后续执行不会再次请求模型。
func (s *Service) CreatePlan(in PlanInput, actor string) (ChangeRequest, error) {
	devices, err := s.resolveTargets(in.DeviceIDs, in.GroupID)
	if err != nil {
		return ChangeRequest{}, err
	}
	byDevice := map[string][]string{}
	verify := map[string][]string{}
	for _, d := range devices {
		var cmds, checks []string
		if in.Operation != "" {
			cmds, checks, err = RenderOperation(d, in.Operation, in.Parameters)
		} else if vendorCommands := in.CommandsByVendor[NormalizeVendor(d.Vendor)]; len(vendorCommands) > 0 {
			cmds = vendorCommands
		} else {
			cmds = in.Commands
		}
		if err != nil {
			return ChangeRequest{}, fmt.Errorf("设备 %s 命令渲染失败: %w", d.Name, err)
		}
		if err := ValidateCommands(cmds); err != nil {
			return ChangeRequest{}, fmt.Errorf("设备 %s: %w", d.Name, err)
		}
		if d.ReadOnly {
			for _, c := range cmds {
				if !ReadOnlyCommand(c) {
					return ChangeRequest{}, fmt.Errorf("设备 %s 为只读设备，拒绝配置命令", d.Name)
				}
			}
		}
		byDevice[d.ID] = cmds
		verify[d.ID] = checks
	}
	risk, reasons, mutating := RiskForPlan(devices, byDevice)
	status := "approved"
	if mutating {
		status = "pending"
	}
	now := time.Now()
	change := ChangeRequest{ID: newID("change"), Title: strings.TrimSpace(in.Title), Intent: strings.TrimSpace(in.Intent), Operation: in.Operation, Parameters: in.Parameters, RiskLevel: risk, RiskReasons: reasons, Status: status, RequiresApproval: mutating, RequestedBy: actorName(actor), CreatedAt: now, UpdatedAt: now}
	if change.Title == "" {
		change.Title = change.Intent
	}
	for _, d := range devices {
		change.Targets = append(change.Targets, ChangeTarget{DeviceID: d.ID, DeviceName: d.Name, Vendor: d.Vendor, Platform: d.Platform, Commands: append([]string(nil), byDevice[d.ID]...), VerificationCommands: append([]string(nil), verify[d.ID]...), Status: "pending"})
	}
	err = s.store.mutate(func(st *persistedState) error { st.Changes = append(st.Changes, change); return nil })
	if err == nil {
		s.audit(actor, "create_plan", "change", change.ID, true, map[string]any{"risk": risk, "targets": len(change.Targets)})
	}
	return change, err
}

func (s *Service) ListChanges() []ChangeRequest {
	out := append([]ChangeRequest{}, s.store.snapshot().Changes...)
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}
func (s *Service) DecideChange(id, actor, reason string, approve bool) (ChangeRequest, error) {
	var out ChangeRequest
	err := s.store.mutate(func(st *persistedState) error {
		for i := range st.Changes {
			c := &st.Changes[i]
			if c.ID != id {
				continue
			}
			if c.Status != "pending" {
				return fmt.Errorf("只有待审批变更可以处理")
			}
			now := time.Now()
			c.DecisionReason = reason
			c.UpdatedAt = now
			if approve {
				c.Status = "approved"
				c.ApprovedBy = actorName(actor)
				c.ApprovedAt = &now
			} else {
				c.Status = "rejected"
				c.RejectedBy = actorName(actor)
				c.RejectedAt = &now
			}
			out = *c
			return nil
		}
		return fmt.Errorf("变更不存在")
	})
	if err == nil {
		s.audit(actor, map[bool]string{true: "approve", false: "reject"}[approve], "change", id, true, map[string]any{"reason": reason})
	}
	return out, err
}

// ExecuteChange 仅执行已批准计划；配置变更会先采集快照，首台失败会停止后续灰度。
func (s *Service) ExecuteChange(ctx context.Context, id, actor string) (ChangeRequest, error) {
	state := s.store.snapshot()
	var change ChangeRequest
	found := false
	for _, c := range state.Changes {
		if c.ID == id {
			change = c
			found = true
			break
		}
	}
	if !found {
		return ChangeRequest{}, fmt.Errorf("变更不存在")
	}
	if change.Status != "approved" {
		return ChangeRequest{}, fmt.Errorf("变更状态为 %s，不能执行", change.Status)
	}
	_ = s.store.mutate(func(st *persistedState) error {
		for i := range st.Changes {
			if st.Changes[i].ID == id {
				st.Changes[i].Status = "running"
				st.Changes[i].UpdatedAt = time.Now()
			}
		}
		return nil
	})
	success := 0
	failed := 0
	mutating := change.RequiresApproval
	for i := range change.Targets {
		target := &change.Targets[i]
		d, err := s.deviceByID(target.DeviceID)
		if err != nil {
			target.Status = "failed"
			target.Error = err.Error()
			failed++
			continue
		}
		if mutating {
			snap, err := s.CaptureConfig(ctx, d.ID, "变更 "+change.ID+" 执行前自动快照", actor)
			if err != nil {
				target.Status = "failed"
				target.Error = "执行前配置快照失败: " + err.Error()
				failed++
				if i == 0 {
					break
				}
				continue
			}
			target.SnapshotID = snap.ID
		}
		r := s.runner.Execute(ctx, d, target.Commands, 120*time.Second)
		target.Output = r.Output
		target.DurationMS = r.DurationMS
		if r.Error != "" {
			target.Status = "failed"
			target.Error = r.Error
			failed++
			if mutating && i == 0 {
				break
			}
			continue
		}
		if len(target.VerificationCommands) > 0 {
			vr := s.runner.Execute(ctx, d, target.VerificationCommands, 60*time.Second)
			target.VerificationOutput = vr.Output
			if vr.Error != "" {
				target.Status = "failed"
				target.Error = "验证失败: " + vr.Error
				failed++
				if mutating && i == 0 {
					break
				}
				continue
			}
		}
		target.Status = "succeeded"
		success++
	}
	for i := range change.Targets {
		if change.Targets[i].Status == "pending" {
			change.Targets[i].Status = "skipped"
		}
	}
	change.Status = "succeeded"
	if failed > 0 && success > 0 {
		change.Status = "partial"
	} else if failed > 0 {
		change.Status = "failed"
	}
	change.Summary = fmt.Sprintf("共 %d 台，成功 %d 台，失败 %d 台，其余因灰度熔断跳过", len(change.Targets), success, failed)
	change.UpdatedAt = time.Now()
	_ = s.store.mutate(func(st *persistedState) error {
		for i := range st.Changes {
			if st.Changes[i].ID == id {
				st.Changes[i] = change
				break
			}
		}
		if failed > 0 {
			st.Alerts = append(st.Alerts, Alert{ID: newID("alert"), Level: "error", Category: "change", Title: "网络变更执行失败", Message: change.Title + "：" + change.Summary, CreatedAt: time.Now()})
		}
		return nil
	})
	s.audit(actor, "execute", "change", id, failed == 0, map[string]any{"success": success, "failed": failed})
	return change, nil
}

// RunInspection 真实执行巡检模板并持久化结果。
func (s *Service) RunInspection(ctx context.Context, name, profile string, deviceIDs []string, groupID, actor string) (InspectionRun, error) {
	devices, err := s.resolveTargets(deviceIDs, groupID)
	if err != nil {
		return InspectionRun{}, err
	}
	run := InspectionRun{ID: newID("inspection"), Name: name, Profile: profile, RequestedBy: actorName(actor), Status: "running", CreatedAt: time.Now()}
	for _, d := range devices {
		run.DeviceIDs = append(run.DeviceIDs, d.ID)
		cmds, err := InspectionCommands(d, profile)
		if err != nil {
			return InspectionRun{}, err
		}
		r := s.runner.Execute(ctx, d, cmds, 90*time.Second)
		target := ChangeTarget{DeviceID: d.ID, DeviceName: d.Name, Vendor: d.Vendor, Platform: d.Platform, Commands: cmds, Output: r.Output, DurationMS: r.DurationMS, Status: "succeeded"}
		if r.Error != "" {
			target.Status = "failed"
			target.Error = r.Error
		}
		run.Results = append(run.Results, target)
	}
	failed := 0
	for _, r := range run.Results {
		if r.Status == "failed" {
			failed++
		}
	}
	run.Status = "succeeded"
	if failed > 0 {
		run.Status = "partial"
	}
	now := time.Now()
	run.CompletedAt = &now
	err = s.store.mutate(func(st *persistedState) error {
		st.Inspections = append(st.Inspections, run)
		for _, r := range run.Results {
			if r.Status == "failed" {
				st.Alerts = append(st.Alerts, Alert{ID: newID("alert"), DeviceID: r.DeviceID, DeviceName: r.DeviceName, Level: "warning", Category: "inspection", Title: "网络设备巡检失败", Message: r.Error, CreatedAt: time.Now()})
			}
		}
		return nil
	})
	if err == nil {
		s.audit(actor, "run", "inspection", run.ID, failed == 0, map[string]any{"failed": failed})
	}
	return run, err
}
func (s *Service) ListInspections() []InspectionRun {
	out := append([]InspectionRun{}, s.store.snapshot().Inspections...)
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}
func (s *Service) ListAlerts() []Alert {
	out := append([]Alert{}, s.store.snapshot().Alerts...)
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}
func (s *Service) ResolveAlert(id, actor, resolution string) (Alert, error) {
	var out Alert
	err := s.store.mutate(func(st *persistedState) error {
		for i := range st.Alerts {
			if st.Alerts[i].ID == id {
				now := time.Now()
				st.Alerts[i].Resolved = true
				st.Alerts[i].ResolvedAt = &now
				st.Alerts[i].ResolvedBy = actorName(actor)
				st.Alerts[i].Resolution = resolution
				out = st.Alerts[i]
				return nil
			}
		}
		return fmt.Errorf("告警不存在")
	})
	if err == nil {
		s.audit(actor, "resolve", "alert", id, true, nil)
	}
	return out, err
}
func (s *Service) ListTopology() []TopologyLink {
	return append([]TopologyLink{}, s.store.snapshot().Topology...)
}
func (s *Service) CreateTopology(link TopologyLink, actor string) (TopologyLink, error) {
	if link.SourceDeviceID == "" || link.TargetDeviceID == "" || link.SourcePort == "" || link.TargetPort == "" {
		return TopologyLink{}, fmt.Errorf("源/目标设备和端口不能为空")
	}
	if _, err := s.deviceByID(link.SourceDeviceID); err != nil {
		return TopologyLink{}, err
	}
	if _, err := s.deviceByID(link.TargetDeviceID); err != nil {
		return TopologyLink{}, err
	}
	link.ID = newID("link")
	link.Status = "active"
	link.UpdatedAt = time.Now()
	err := s.store.mutate(func(st *persistedState) error { st.Topology = append(st.Topology, link); return nil })
	if err == nil {
		s.audit(actor, "create", "topology", link.ID, true, nil)
	}
	return link, err
}
func (s *Service) DeleteTopology(id, actor string) error {
	err := s.store.mutate(func(st *persistedState) error {
		for i, x := range st.Topology {
			if x.ID == id {
				st.Topology = append(st.Topology[:i], st.Topology[i+1:]...)
				return nil
			}
		}
		return fmt.Errorf("拓扑链路不存在")
	})
	if err == nil {
		s.audit(actor, "delete", "topology", id, true, nil)
	}
	return err
}
func (s *Service) ListAudit(limit int) []AuditEntry {
	out := append([]AuditEntry{}, s.store.snapshot().Audit...)
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	if len(out) > limit {
		out = out[len(out)-limit:]
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}
