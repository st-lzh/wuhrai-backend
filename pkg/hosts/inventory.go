package hosts

import (
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/st-lzh/kubelet-wuhrai/pkg/ssh"
	"k8s.io/klog/v2"
	"sigs.k8s.io/yaml"
)

// HostEntry 主机清单中的单个主机条目
type HostEntry struct {
	Name        string            `json:"name" yaml:"name"`
	IP          string            `json:"ip" yaml:"ip"`
	Port        int               `json:"port,omitempty" yaml:"port,omitempty"`
	Username    string            `json:"username,omitempty" yaml:"username,omitempty"`
	Password    string            `json:"password,omitempty" yaml:"password,omitempty"`
	KeyPath     string            `json:"keyPath,omitempty" yaml:"keyPath,omitempty"`
	AuthType    string            `json:"authType,omitempty" yaml:"authType,omitempty"`
	Labels      map[string]string `json:"labels,omitempty" yaml:"labels,omitempty"`
	Description string            `json:"description,omitempty" yaml:"description,omitempty"`
	// JumpHost 引用 `jumphosts:` 段里某条 entry 的 Name。
	// 留空 = 直连。常用于内网/堡垒机场景。
	JumpHost string `json:"jumpHost,omitempty" yaml:"jumpHost,omitempty"`
}

// DefaultConfig 默认连接配置
type DefaultConfig struct {
	Port     int    `json:"port,omitempty" yaml:"port,omitempty"`
	Username string `json:"username,omitempty" yaml:"username,omitempty"`
	AuthType string `json:"authType,omitempty" yaml:"authType,omitempty"`
	KeyPath  string `json:"keyPath,omitempty" yaml:"keyPath,omitempty"`
	Password string `json:"password,omitempty" yaml:"password,omitempty"`
}

// InventoryFile YAML 文件根结构
type InventoryFile struct {
	Hosts     []HostEntry   `json:"hosts" yaml:"hosts"`
	Defaults  DefaultConfig `json:"defaults,omitempty" yaml:"defaults,omitempty"`
	JumpHosts []HostEntry   `json:"jumphosts,omitempty" yaml:"jumphosts,omitempty"`
}

// Inventory 主机清单（线程安全）
type Inventory struct {
	mu        sync.RWMutex
	hosts     []HostEntry
	defaults  DefaultConfig
	filePath  string
	jumpHosts map[string]HostEntry // 按 Name 索引，便于 HostEntry.JumpHost 引用

	// OS facts 缓存（P1-6）：首次访问 GetFactsCached / ProbeFacts 时懒初始化。
	// 故意不在 LoadFromFile 里强制构造，避免破坏既有的 Inventory 构造路径与测试。
	factsOnce sync.Once
	facts     *factsCache
}

// NewInventory 从调用方提供的主机条目构造一份内存清单。
// 它用于 Web 聊天按当前用户授权范围动态注入批量目标；条目会经过与
// hosts.yaml 相同的严格校验和默认值处理，但不会落盘，也不会修改全局清单。
func NewInventory(entries []HostEntry) (*Inventory, error) {
	file := &InventoryFile{Hosts: append([]HostEntry(nil), entries...)}
	if err := validateInventoryFile(file, true); err != nil {
		return nil, fmt.Errorf("动态主机清单校验失败: %w", err)
	}

	inv := &Inventory{
		hosts:     file.Hosts,
		filePath:  "<request>",
		jumpHosts: map[string]HostEntry{},
	}
	inv.applyDefaults()
	return inv, nil
}

// LoadFromFile 从 YAML 文件加载主机清单（默认严格模式：校验失败拒绝加载）。
// 若需要旧版宽松模式，使用 LoadFromFileLenient（仅打 warning，不报错）。
func LoadFromFile(filePath string) (*Inventory, error) {
	return loadFromFile(filePath, true)
}

// LoadFromFileLenient 旧版宽松模式：缺 name / 重复 / jumphost 悬挂引用只打 warning。
// 兼容历史 hosts.yaml，不推荐新部署使用。
func LoadFromFileLenient(filePath string) (*Inventory, error) {
	return loadFromFile(filePath, false)
}

func loadFromFile(filePath string, strict bool) (*Inventory, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("读取主机清单文件失败 %s: %w", filePath, err)
	}

	var file InventoryFile
	if err := yaml.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("解析主机清单 YAML 失败: %w", err)
	}

	if err := validateInventoryFile(&file, strict); err != nil {
		return nil, fmt.Errorf("主机清单校验失败 %s: %w", filePath, err)
	}

	inv := &Inventory{
		hosts:     file.Hosts,
		defaults:  file.Defaults,
		filePath:  filePath,
		jumpHosts: make(map[string]HostEntry, len(file.JumpHosts)),
	}

	inv.applyDefaults()

	// 注册 jumphosts；jumphost 本身也享受 defaults，但不允许它再引用另一个 jumphost。
	for _, j := range file.JumpHosts {
		applyDefaultsToEntry(&j, inv.defaults)
		j.JumpHost = "" // 一级跳板，强制清空
		if j.Name == "" {
			klog.Warningf("[HostInventory] 跳过缺 name 的 jumphost: %+v", j)
			continue
		}
		if _, dup := inv.jumpHosts[j.Name]; dup {
			klog.Warningf("[HostInventory] 跳板机名冲突，覆盖: %s", j.Name)
		}
		inv.jumpHosts[j.Name] = j
	}

	// 验证每条 host.JumpHost 指向的跳板都存在；strict 模式校验已经做过，此处仅 debug。
	for _, h := range inv.hosts {
		if h.JumpHost == "" {
			continue
		}
		if _, ok := inv.jumpHosts[h.JumpHost]; !ok {
			klog.Warningf("[HostInventory] host %s 引用了未定义的 jumphost %q",
				h.Name, h.JumpHost)
		}
	}

	klog.Infof("[HostInventory] 已加载 %d 台主机 + %d 台跳板机 从 %s (strict=%v)",
		len(inv.hosts), len(inv.jumpHosts), filePath, strict)
	for _, h := range inv.hosts {
		klog.V(2).Infof("  - %s (%s) labels=%v", h.Name, h.IP, h.Labels)
	}

	return inv, nil
}

// validateInventoryFile 在 strict 模式下对 hosts.yaml 做静态校验：
//   - hosts/jumphosts 每条都必须有非空 name + ip
//   - name 在各自集合内不得重名
//   - host.jumpHost 必须指向已存在的 jumphost
//   - authType 必须是 password / key / agent 之一（空 = 默认 password，允许）
//   - port 范围（0 = 用默认，允许；其它必须在 1..65535）
//
// 宽松模式下仅打 warning。
func validateInventoryFile(file *InventoryFile, strict bool) error {
	if file == nil {
		return fmt.Errorf("inventory 文件根为空")
	}
	if len(file.Hosts) == 0 {
		// 0 主机不算错（运维助手刚启动），但 warning 提示
		klog.Warningf("[HostInventory] hosts: 列表为空")
	}

	var errs []string
	report := func(msg string) {
		if strict {
			errs = append(errs, msg)
		} else {
			klog.Warningf("[HostInventory] %s", msg)
		}
	}

	validAuth := map[string]bool{"": true, "password": true, "key": true, "agent": true}

	// jumphost 校验 + 索引
	jumpSet := map[string]bool{}
	for i, j := range file.JumpHosts {
		ctx := fmt.Sprintf("jumphosts[%d] (name=%q)", i, j.Name)
		if j.Name == "" {
			report(ctx + ": 缺 name")
		}
		if j.IP == "" {
			report(ctx + ": 缺 ip")
		}
		if j.Port != 0 && (j.Port < 1 || j.Port > 65535) {
			report(fmt.Sprintf("%s: port=%d 不在 1..65535", ctx, j.Port))
		}
		if !validAuth[j.AuthType] {
			report(fmt.Sprintf("%s: authType=%q 必须为 password|key|agent", ctx, j.AuthType))
		}
		if j.JumpHost != "" {
			report(ctx + ": jumphost 不允许再嵌套 jumpHost 字段")
		}
		if j.Name != "" {
			if jumpSet[j.Name] {
				report(ctx + ": jumphost 名重复")
			}
			jumpSet[j.Name] = true
		}
	}

	// hosts 校验
	hostSet := map[string]bool{}
	for i, h := range file.Hosts {
		ctx := fmt.Sprintf("hosts[%d] (name=%q)", i, h.Name)
		if h.Name == "" {
			report(ctx + ": 缺 name")
		}
		if h.IP == "" {
			report(ctx + ": 缺 ip")
		}
		if h.Port != 0 && (h.Port < 1 || h.Port > 65535) {
			report(fmt.Sprintf("%s: port=%d 不在 1..65535", ctx, h.Port))
		}
		if !validAuth[h.AuthType] {
			report(fmt.Sprintf("%s: authType=%q 必须为 password|key|agent", ctx, h.AuthType))
		}
		if h.JumpHost != "" && !jumpSet[h.JumpHost] {
			report(fmt.Sprintf("%s: 引用未定义的 jumphost %q", ctx, h.JumpHost))
		}
		if h.Name != "" {
			if hostSet[h.Name] {
				report(ctx + ": host 名重复")
			}
			hostSet[h.Name] = true
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("发现 %d 个错误:\n  - %s", len(errs), strings.Join(errs, "\n  - "))
	}
	return nil
}

// applyDefaults 对所有主机应用默认配置
func (inv *Inventory) applyDefaults() {
	for i := range inv.hosts {
		applyDefaultsToEntry(&inv.hosts[i], inv.defaults)
	}
}

// applyDefaultsToEntry 抽出来供 jumphost 等同处理。
func applyDefaultsToEntry(h *HostEntry, d DefaultConfig) {
	if h.Port == 0 {
		h.Port = d.Port
		if h.Port == 0 {
			h.Port = 22
		}
	}
	if h.Username == "" {
		h.Username = d.Username
		if h.Username == "" {
			h.Username = "root"
		}
	}
	if h.AuthType == "" {
		h.AuthType = d.AuthType
		if h.AuthType == "" {
			h.AuthType = "password"
		}
	}
	if h.KeyPath == "" && d.KeyPath != "" {
		h.KeyPath = d.KeyPath
	}
	if h.Password == "" && d.Password != "" {
		h.Password = d.Password
	}
	if h.Labels == nil {
		h.Labels = make(map[string]string)
	}
}

// AllHosts 返回所有主机
func (inv *Inventory) AllHosts() []HostEntry {
	inv.mu.RLock()
	defer inv.mu.RUnlock()
	result := make([]HostEntry, len(inv.hosts))
	copy(result, inv.hosts)
	return result
}

// FindByName 按名称精确/模糊查找
func (inv *Inventory) FindByName(name string) *HostEntry {
	inv.mu.RLock()
	defer inv.mu.RUnlock()
	nameLower := strings.ToLower(name)

	// 精确匹配
	for _, h := range inv.hosts {
		if strings.ToLower(h.Name) == nameLower {
			entry := h
			return &entry
		}
	}
	// 模糊匹配
	for _, h := range inv.hosts {
		if strings.Contains(strings.ToLower(h.Name), nameLower) {
			entry := h
			return &entry
		}
	}
	return nil
}

// FindByIP 按 IP 查找
func (inv *Inventory) FindByIP(ip string) *HostEntry {
	inv.mu.RLock()
	defer inv.mu.RUnlock()
	for _, h := range inv.hosts {
		if h.IP == ip {
			entry := h
			return &entry
		}
	}
	return nil
}

// FindByLabel 按标签 key=value 查找
func (inv *Inventory) FindByLabel(key, value string) []HostEntry {
	inv.mu.RLock()
	defer inv.mu.RUnlock()
	var result []HostEntry
	for _, h := range inv.hosts {
		if h.Labels[key] == value {
			result = append(result, h)
		}
	}
	return result
}

// Filter 按 K8s 风格 label selector 表达式筛选主机。
// 空 selector => 返回所有主机。
// 语法见 ParseSelector。
func (inv *Inventory) Filter(selector string) ([]HostEntry, error) {
	sel, err := ParseSelector(selector)
	if err != nil {
		return nil, err
	}
	inv.mu.RLock()
	defer inv.mu.RUnlock()
	out := make([]HostEntry, 0, len(inv.hosts))
	for _, h := range inv.hosts {
		if sel.Matches(h.Labels) {
			entry := h
			out = append(out, entry)
		}
	}
	return out, nil
}

// ToSSHHostConfig 将 HostEntry 转换为 ssh.HostConfig（不解析 jumphost 引用）。
// 需要 jumphost 链时调用 Inventory.ResolveSSHHostConfig。
func (h *HostEntry) ToSSHHostConfig() *ssh.HostConfig {
	return &ssh.HostConfig{
		ID:       h.Name,
		Name:     h.Name,
		IP:       h.IP,
		Port:     h.Port,
		Username: h.Username,
		Password: h.Password,
		KeyPath:  h.KeyPath,
		AuthType: h.AuthType,
	}
}

// ResolveSSHHostConfig 把 HostEntry 转成带 JumpHost 链的 ssh.HostConfig。
// 引用了未注册的 jumphost 时返回错误（拒绝静默连不上）。
func (inv *Inventory) ResolveSSHHostConfig(h HostEntry) (*ssh.HostConfig, error) {
	cfg := h.ToSSHHostConfig()
	if h.JumpHost == "" {
		return cfg, nil
	}
	inv.mu.RLock()
	j, ok := inv.jumpHosts[h.JumpHost]
	inv.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("host %s 引用未定义的 jumphost %q", h.Name, h.JumpHost)
	}
	cfg.JumpHost = j.ToSSHHostConfig()
	return cfg, nil
}

// ToSSHHostConfigs 批量转换为 ssh.HostConfig（保留旧语义：不解析 jumphost）。
// 需要 jumphost 链时改用 ToSSHHostConfigsWithJumpHost。
func (inv *Inventory) ToSSHHostConfigs() []*ssh.HostConfig {
	inv.mu.RLock()
	defer inv.mu.RUnlock()
	result := make([]*ssh.HostConfig, 0, len(inv.hosts))
	for _, h := range inv.hosts {
		result = append(result, h.ToSSHHostConfig())
	}
	return result
}

// ToSSHHostConfigsWithJumpHost 与 ToSSHHostConfigs 同，但每条都解析 JumpHost 引用。
// 引用错误的条目会被跳过并打 warning（保留批量执行的 best-effort 语义）。
func (inv *Inventory) ToSSHHostConfigsWithJumpHost() []*ssh.HostConfig {
	inv.mu.RLock()
	defer inv.mu.RUnlock()
	result := make([]*ssh.HostConfig, 0, len(inv.hosts))
	for _, h := range inv.hosts {
		cfg := h.ToSSHHostConfig()
		if h.JumpHost != "" {
			if j, ok := inv.jumpHosts[h.JumpHost]; ok {
				cfg.JumpHost = j.ToSSHHostConfig()
			} else {
				klog.Warningf("[HostInventory] host %s 引用未定义的 jumphost %q，跳过 jumphost", h.Name, h.JumpHost)
			}
		}
		result = append(result, cfg)
	}
	return result
}

// JumpHosts 返回当前所有注册的跳板机条目（用于 UI / 调试）
func (inv *Inventory) JumpHosts() []HostEntry {
	inv.mu.RLock()
	defer inv.mu.RUnlock()
	result := make([]HostEntry, 0, len(inv.jumpHosts))
	for _, j := range inv.jumpHosts {
		result = append(result, j)
	}
	return result
}

// ForPrompt 生成注入系统提示词的主机清单文本
func (inv *Inventory) ForPrompt() string {
	inv.mu.RLock()
	defer inv.mu.RUnlock()

	if len(inv.hosts) == 0 {
		return ""
	}

	var sb strings.Builder
	sb.WriteString("## Available Managed Servers\n\n")
	sb.WriteString("You have SSH access to the following servers. ")
	sb.WriteString("When the user mentions a server by name, IP, label, or description, ")
	sb.WriteString("identify the correct server and execute commands on it via the bash tool.\n\n")
	sb.WriteString("| Name | IP | Labels | Description |\n")
	sb.WriteString("|------|-----|--------|-------------|\n")

	for _, h := range inv.hosts {
		var labelParts []string
		for k, v := range h.Labels {
			labelParts = append(labelParts, k+"="+v)
		}
		labels := strings.Join(labelParts, ", ")
		sb.WriteString(fmt.Sprintf("| %s | %s | %s | %s |\n",
			h.Name, h.IP, labels, h.Description))
	}

	return sb.String()
}
