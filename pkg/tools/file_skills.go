package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"k8s.io/klog/v2"
	"sigs.k8s.io/yaml"
)

// strictSkillLoad 控制是否在 schema 校验失败时把 skill 文件视为加载失败。
// 默认 false（旧版宽松行为：单条 skill 出错只跳过该条，继续加载其它）。
// 启动期可调用 SetStrictSkillLoad(true) 切到严格模式。
var strictSkillLoad bool

// SetStrictSkillLoad 切换严格 schema 校验模式。
// true: file_skills.go 的加载器在任何 skill 校验失败时返回 error（拒绝启动），便于 CI/CD 早失败。
// false (默认): 校验失败的 skill 被跳过，其他正常加载。
func SetStrictSkillLoad(v bool) { strictSkillLoad = v }

// StrictSkillLoad 返回当前是否启用严格模式。
func StrictSkillLoad() bool { return strictSkillLoad }

// validateSkillSchema 是 P1-13 的 schema 校验入口：
// 接收已 yaml.Unmarshal 出的 SkillConfig，按必填字段 + executor 类型一致性做检查，
// 返回首个错误（NewSkillTool 内还会再做一遍更深入的模板编译校验）。
//
// 这里只覆盖"yaml 字段缺漏"层面的快速 check，确保 frontmatter 错误的 skill 在加载阶段就显式失败，
// 而不是等到运行期再爆。
func validateSkillSchema(cfg SkillConfig, sourceFile string) error {
	if strings.TrimSpace(cfg.Name) == "" {
		return fmt.Errorf("%s: name 字段必填", sourceFile)
	}
	if strings.TrimSpace(cfg.Description) == "" {
		return fmt.Errorf("%s: description 字段必填 (skill=%s)", sourceFile, cfg.Name)
	}
	if strings.TrimSpace(cfg.Executor.Type) == "" {
		return fmt.Errorf("%s: executor.type 必填 (skill=%s)", sourceFile, cfg.Name)
	}
	// executor 类型对应字段
	switch cfg.Executor.Type {
	case ExecutorShell, ExecutorKubectl, ExecutorHelm, ExecutorTerraform:
		if strings.TrimSpace(cfg.Executor.Command) == "" {
			return fmt.Errorf("%s: executor.command 在 %s 类型下必填 (skill=%s)", sourceFile, cfg.Executor.Type, cfg.Name)
		}
	case ExecutorHTTP:
		if strings.TrimSpace(cfg.Executor.URL) == "" {
			return fmt.Errorf("%s: executor.url 在 http 类型下必填 (skill=%s)", sourceFile, cfg.Name)
		}
	default:
		return fmt.Errorf("%s: 未知的 executor.type=%q (skill=%s)，支持 shell|kubectl|helm|terraform|http",
			sourceFile, cfg.Executor.Type, cfg.Name)
	}
	// parameter 唯一性
	seen := map[string]bool{}
	for _, p := range cfg.Parameters {
		if p.Name == "" {
			return fmt.Errorf("%s: parameter 缺 name (skill=%s)", sourceFile, cfg.Name)
		}
		if seen[p.Name] {
			return fmt.Errorf("%s: 参数 %q 重复 (skill=%s)", sourceFile, p.Name, cfg.Name)
		}
		seen[p.Name] = true
	}
	// approval policy 取值
	if cfg.ApprovalPolicy != "" {
		switch cfg.ApprovalPolicy {
		case ApprovalPolicyNone, ApprovalPolicyAlways, ApprovalPolicyRiskBased:
		default:
			return fmt.Errorf("%s: 非法 approvalPolicy=%q (skill=%s)，支持 none|always|risk_based",
				sourceFile, cfg.ApprovalPolicy, cfg.Name)
		}
	}
	// env 不允许重复 name
	envSeen := map[string]bool{}
	for _, e := range cfg.Executor.Env {
		if e.Name == "" {
			return fmt.Errorf("%s: executor.env 条目缺 name (skill=%s)", sourceFile, cfg.Name)
		}
		if envSeen[e.Name] {
			return fmt.Errorf("%s: env 变量 %q 重复 (skill=%s)", sourceFile, e.Name, cfg.Name)
		}
		envSeen[e.Name] = true
	}
	return nil
}

// LoadSkillsFromDir 从目录加载所有技能配置（支持 YAML 和 Markdown frontmatter 格式）
func LoadSkillsFromDir(dirPath string) ([]SkillConfig, error) {
	info, err := os.Stat(dirPath)
	if err != nil {
		if os.IsNotExist(err) {
			klog.V(2).Infof("[FileSkills] 技能目录不存在，跳过: %s", dirPath)
			return nil, nil
		}
		return nil, fmt.Errorf("检查技能目录失败 %s: %w", dirPath, err)
	}

	if !info.IsDir() {
		return nil, fmt.Errorf("技能路径不是目录: %s", dirPath)
	}

	entries, err := os.ReadDir(dirPath)
	if err != nil {
		return nil, fmt.Errorf("读取技能目录失败 %s: %w", dirPath, err)
	}

	var allSkills []SkillConfig

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}

		name := entry.Name()
		ext := strings.ToLower(filepath.Ext(name))
		if ext != ".yaml" && ext != ".yml" && ext != ".md" {
			continue
		}

		filePath := filepath.Join(dirPath, name)
		var skills []SkillConfig
		var err error

		if ext == ".md" {
			skill, parseErr := loadSkillFromMarkdown(filePath)
			if parseErr != nil {
				err = parseErr
			} else {
				skills = []SkillConfig{skill}
			}
		} else {
			skills, err = loadSkillFile(filePath)
		}
		if err != nil {
			if strictSkillLoad {
				return nil, fmt.Errorf("加载技能文件失败 %s: %w", filePath, err)
			}
			klog.Warningf("[FileSkills] 加载技能文件失败 %s: %v", filePath, err)
			continue
		}

		// P1-13: schema 校验
		validSkills := make([]SkillConfig, 0, len(skills))
		for _, s := range skills {
			if vErr := validateSkillSchema(s, filePath); vErr != nil {
				if strictSkillLoad {
					return nil, vErr
				}
				klog.Warningf("[FileSkills] schema 校验失败，跳过: %v", vErr)
				continue
			}
			// 记录源文件路径，供 Web 编辑器读取原始 YAML
			s.SourceFile = filePath
			validSkills = append(validSkills, s)
		}

		allSkills = append(allSkills, validSkills...)
		klog.Infof("[FileSkills] 从 %s 加载了 %d 个技能（校验通过 %d）", name, len(skills), len(validSkills))
	}

	return allSkills, nil
}

// ParseAndValidateSkillContent 是 Web 编辑器写入前的"试解析 + 校验"入口。
//
// 输入：
//   - content   要写入的原始字节
//   - ext       文件扩展名（".yaml" / ".yml" / ".md"）；决定走 YAML 还是 Markdown frontmatter 解析
//   - srcLabel  错误信息里的来源标识（如文件名）；不会被写到文件
//
// 流程：parse → validateSkillSchema（每条 skill 都要过）→ 返回解析出的 skill 列表
// 任一步骤失败立即返回 error；不修改磁盘任何文件（纯试解析）。
//
// 不强制 strictSkillLoad；校验始终严格（Web 写入必须明确拒绝错的内容，否则下次启动崩）。
func ParseAndValidateSkillContent(content []byte, ext, srcLabel string) ([]SkillConfig, error) {
	ext = strings.ToLower(ext)
	var skills []SkillConfig
	var err error

	switch ext {
	case ".md":
		// Markdown frontmatter 单 skill；走 buildSkillFromFrontmatter
		sk, perr := parseSkillFromMarkdownBytes(content)
		if perr != nil {
			return nil, fmt.Errorf("Markdown frontmatter 解析失败: %w", perr)
		}
		skills = []SkillConfig{sk}
	case ".yaml", ".yml", "":
		// YAML：先试数组、再试单对象
		var arr []SkillConfig
		if uErr := yaml.Unmarshal(content, &arr); uErr == nil && len(arr) > 0 && arr[0].Name != "" {
			skills = arr
		} else {
			var single SkillConfig
			if uErr := yaml.Unmarshal(content, &single); uErr != nil {
				return nil, fmt.Errorf("YAML 解析失败: %w", uErr)
			}
			if single.Name == "" {
				return nil, fmt.Errorf("技能名称为空")
			}
			skills = []SkillConfig{single}
		}
	default:
		return nil, fmt.Errorf("不支持的扩展名 %q（仅支持 .yaml / .yml / .md）", ext)
	}

	for i, s := range skills {
		if err = validateSkillSchema(s, srcLabel); err != nil {
			return nil, fmt.Errorf("schema 校验失败（第 %d 条）: %w", i+1, err)
		}
	}
	return skills, nil
}

// loadSkillFile 加载单个 YAML 技能文件（支持单对象和数组格式）
func loadSkillFile(filePath string) ([]SkillConfig, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return nil, err
	}

	// 先尝试解析为数组
	var skills []SkillConfig
	if err := yaml.Unmarshal(data, &skills); err == nil && len(skills) > 0 && skills[0].Name != "" {
		return skills, nil
	}

	// 再尝试解析为单个对象
	var single SkillConfig
	if err := yaml.Unmarshal(data, &single); err != nil {
		return nil, fmt.Errorf("YAML 解析失败: %w", err)
	}

	if single.Name == "" {
		return nil, fmt.Errorf("技能名称为空")
	}

	return []SkillConfig{single}, nil
}

// loadSkillFromMarkdown 从 Markdown 文件（YAML frontmatter + Markdown body）解析技能配置
func loadSkillFromMarkdown(filePath string) (SkillConfig, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return SkillConfig{}, err
	}
	cfg, err := parseSkillFromMarkdownBytes(data)
	if err != nil {
		// 把文件名附进错误（loadSkillFromMarkdown 之前是这么做的，保持向后兼容）
		return SkillConfig{}, fmt.Errorf("%w (%s)", err, filePath)
	}
	return cfg, nil
}

// parseSkillFromMarkdownBytes 把 Markdown frontmatter 字节流解析成 SkillConfig。
// 抽出来便于 Web 编辑器在写入前做"试解析"，不读磁盘。
func parseSkillFromMarkdownBytes(data []byte) (SkillConfig, error) {
	content := strings.TrimSpace(string(data))

	if !strings.HasPrefix(content, "---") {
		return SkillConfig{}, fmt.Errorf("markdown 文件缺少 YAML frontmatter")
	}

	rest := content[3:]
	idx := strings.Index(rest, "\n---")
	if idx < 0 {
		return SkillConfig{}, fmt.Errorf("markdown 文件 frontmatter 未闭合")
	}

	frontmatter := strings.TrimSpace(rest[:idx])

	var config SkillConfig
	if err := yaml.Unmarshal([]byte(frontmatter), &config); err != nil {
		return SkillConfig{}, fmt.Errorf("解析 frontmatter YAML 失败: %w", err)
	}

	if config.Name == "" {
		return SkillConfig{}, fmt.Errorf("技能名称为空")
	}

	return config, nil
}

// RegisterFileSkills 将文件加载的技能注册到 Tools 实例
func RegisterFileSkills(t *Tools, skills []SkillConfig) {
	for _, skillConfig := range skills {
		skillConfig.IsBuiltin = false

		if existing := t.Lookup(skillConfig.Name); existing != nil {
			klog.V(2).Infof("[FileSkills] 技能 %s 已存在，跳过文件版本", skillConfig.Name)
			continue
		}

		skillTool, err := NewSkillTool(skillConfig)
		if err != nil {
			klog.Warningf("[FileSkills] 创建技能失败 %s: %v", skillConfig.Name, err)
			continue
		}

		t.RegisterTool(skillTool)
		klog.Infof("[FileSkills] 已注册文件技能: %s (category=%s)", skillConfig.Name, skillConfig.Category)
	}
}
