package network

import "time"

// Device 表示一台可由网络执行引擎管理的设备。PasswordRef/KeyRef 只能保存 secret:// 引用。
type Device struct {
	ID               string             `json:"id"`
	Name             string             `json:"name"`
	DisplayName      string             `json:"displayName,omitempty"`
	Type             string             `json:"type"`
	Vendor           string             `json:"vendor"`
	Platform         string             `json:"platform"`
	Model            string             `json:"model,omitempty"`
	OSVersion        string             `json:"osVersion,omitempty"`
	ManagementIP     string             `json:"managementIp"`
	Port             int                `json:"port"`
	Username         string             `json:"username"`
	AuthType         string             `json:"authType"`
	PasswordRef      string             `json:"passwordRef,omitempty"`
	KeyRef           string             `json:"keyRef,omitempty"`
	GroupID          string             `json:"groupId,omitempty"`
	Tags             []string           `json:"tags,omitempty"`
	Location         string             `json:"location,omitempty"`
	Environment      string             `json:"environment,omitempty"`
	Status           string             `json:"status"`
	LastConnectedAt  *time.Time         `json:"lastConnectedAt,omitempty"`
	LastError        string             `json:"lastError,omitempty"`
	ReadOnly         bool               `json:"readOnly"`
	Capabilities     DeviceCapabilities `json:"capabilities"`
	ConnectionMethod string             `json:"connectionMethod"`
	Description      string             `json:"description,omitempty"`
	CreatedAt        time.Time          `json:"createdAt"`
	UpdatedAt        time.Time          `json:"updatedAt"`
	CreatedBy        string             `json:"createdBy,omitempty"`
	UpdatedBy        string             `json:"updatedBy,omitempty"`
}

// DeviceCapabilities 描述设备已经验证过的能力，而不是厂商宣传能力。
type DeviceCapabilities struct {
	SSH               bool `json:"ssh"`
	NETCONF           bool `json:"netconf"`
	RESTCONF          bool `json:"restconf"`
	GNMI              bool `json:"gnmi"`
	SNMP              bool `json:"snmp"`
	ConfigBackup      bool `json:"configBackup"`
	CandidateConfig   bool `json:"candidateConfig"`
	CommitConfirm     bool `json:"commitConfirm"`
	AutomaticRollback bool `json:"automaticRollback"`
}

// DeviceView 是面向 API 的脱敏设备视图。
type DeviceView struct {
	Device
	HasCredential bool `json:"hasCredential"`
}

// View 返回不含 secret 引用的设备视图。
func (d Device) View() DeviceView {
	v := d
	v.PasswordRef = ""
	v.KeyRef = ""
	return DeviceView{Device: v, HasCredential: d.PasswordRef != "" || d.KeyRef != ""}
}

// Group 是设备的共享分组；AI 的 @分组 解析依赖它。
type Group struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	Color       string    `json:"color,omitempty"`
	Environment string    `json:"environment,omitempty"`
	Tags        []string  `json:"tags,omitempty"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// ConfigSnapshot 是真实采集到的运行配置版本；失败时不会创建空快照。
type ConfigSnapshot struct {
	ID          string    `json:"id"`
	DeviceID    string    `json:"deviceId"`
	DeviceName  string    `json:"deviceName"`
	Version     int       `json:"version"`
	Content     string    `json:"content,omitempty"`
	ContentHash string    `json:"contentHash"`
	Source      string    `json:"source"`
	Reason      string    `json:"reason,omitempty"`
	CapturedBy  string    `json:"capturedBy"`
	CreatedAt   time.Time `json:"createdAt"`
}

// ChangeRequest 保存从计划、审批到执行和验证的完整状态机。
type ChangeRequest struct {
	ID               string            `json:"id"`
	Title            string            `json:"title"`
	Intent           string            `json:"intent"`
	Operation        string            `json:"operation"`
	Parameters       map[string]string `json:"parameters,omitempty"`
	RiskLevel        string            `json:"riskLevel"`
	RiskReasons      []string          `json:"riskReasons,omitempty"`
	Status           string            `json:"status"`
	RequiresApproval bool              `json:"requiresApproval"`
	Targets          []ChangeTarget    `json:"targets"`
	RequestedBy      string            `json:"requestedBy"`
	ApprovedBy       string            `json:"approvedBy,omitempty"`
	ApprovedAt       *time.Time        `json:"approvedAt,omitempty"`
	RejectedBy       string            `json:"rejectedBy,omitempty"`
	RejectedAt       *time.Time        `json:"rejectedAt,omitempty"`
	DecisionReason   string            `json:"decisionReason,omitempty"`
	Summary          string            `json:"summary,omitempty"`
	CreatedAt        time.Time         `json:"createdAt"`
	UpdatedAt        time.Time         `json:"updatedAt"`
}

// ChangeTarget 保存每台设备经厂商适配后得到的命令和真实结果。
type ChangeTarget struct {
	DeviceID             string   `json:"deviceId"`
	DeviceName           string   `json:"deviceName"`
	Vendor               string   `json:"vendor"`
	Platform             string   `json:"platform"`
	Commands             []string `json:"commands"`
	VerificationCommands []string `json:"verificationCommands,omitempty"`
	Status               string   `json:"status"`
	Output               string   `json:"output,omitempty"`
	VerificationOutput   string   `json:"verificationOutput,omitempty"`
	Error                string   `json:"error,omitempty"`
	DurationMS           int64    `json:"durationMs,omitempty"`
	SnapshotID           string   `json:"snapshotId,omitempty"`
}

// InspectionRun 保存一次真实巡检及逐设备输出。
type InspectionRun struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Profile     string         `json:"profile"`
	DeviceIDs   []string       `json:"deviceIds"`
	Status      string         `json:"status"`
	Results     []ChangeTarget `json:"results"`
	RequestedBy string         `json:"requestedBy"`
	CreatedAt   time.Time      `json:"createdAt"`
	CompletedAt *time.Time     `json:"completedAt,omitempty"`
}

// Alert 表示巡检或外部采集产生的持久化网络告警。
type Alert struct {
	ID         string     `json:"id"`
	DeviceID   string     `json:"deviceId,omitempty"`
	DeviceName string     `json:"deviceName,omitempty"`
	Level      string     `json:"level"`
	Category   string     `json:"category"`
	Title      string     `json:"title"`
	Message    string     `json:"message"`
	Resolved   bool       `json:"resolved"`
	ResolvedBy string     `json:"resolvedBy,omitempty"`
	ResolvedAt *time.Time `json:"resolvedAt,omitempty"`
	Resolution string     `json:"resolution,omitempty"`
	CreatedAt  time.Time  `json:"createdAt"`
}

// TopologyLink 表示两台设备之间的真实或人工确认链路。
type TopologyLink struct {
	ID             string    `json:"id"`
	SourceDeviceID string    `json:"sourceDeviceId"`
	SourcePort     string    `json:"sourcePort"`
	TargetDeviceID string    `json:"targetDeviceId"`
	TargetPort     string    `json:"targetPort"`
	Protocol       string    `json:"protocol,omitempty"`
	Status         string    `json:"status"`
	Discovered     bool      `json:"discovered"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

// AuditEntry 是不可从 API 删除的网络操作审计记录。
type AuditEntry struct {
	ID         string         `json:"id"`
	Actor      string         `json:"actor"`
	Action     string         `json:"action"`
	Resource   string         `json:"resource"`
	ResourceID string         `json:"resourceId,omitempty"`
	Success    bool           `json:"success"`
	Details    map[string]any `json:"details,omitempty"`
	CreatedAt  time.Time      `json:"createdAt"`
}

type persistedState struct {
	Devices     []Device         `json:"devices"`
	Groups      []Group          `json:"groups"`
	Snapshots   []ConfigSnapshot `json:"snapshots"`
	Changes     []ChangeRequest  `json:"changes"`
	Inspections []InspectionRun  `json:"inspections"`
	Alerts      []Alert          `json:"alerts"`
	Topology    []TopologyLink   `json:"topology"`
	Audit       []AuditEntry     `json:"audit"`
}
