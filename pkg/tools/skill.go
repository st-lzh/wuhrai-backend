package tools

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"text/template"
	"time"

	"github.com/st-lzh/kubelet-wuhrai/gollm"
	"github.com/st-lzh/kubelet-wuhrai/pkg/approval"
	"github.com/st-lzh/kubelet-wuhrai/pkg/improve"
	"github.com/st-lzh/kubelet-wuhrai/pkg/journal"
	"github.com/st-lzh/kubelet-wuhrai/pkg/security"
	"github.com/st-lzh/kubelet-wuhrai/pkg/ssh"
	"k8s.io/klog/v2"
)

// 支持的 Executor 类型常量
const (
	ExecutorShell     = "shell"
	ExecutorKubectl   = "kubectl"
	ExecutorHelm      = "helm"
	ExecutorTerraform = "terraform"
	ExecutorHTTP      = "http"
)

// Skill 级 approval 策略
const (
	ApprovalPolicyNone      = "none"       // 默认；不强制 skill 级审批，仍走全局风险评估
	ApprovalPolicyAlways    = "always"     // 每次执行前必须审批
	ApprovalPolicyRiskBased = "risk_based" // 仅当风险评估 ≥ medium（含覆盖值）时审批
)

// dry_run 是 skill 工具默认提供的元参数名；调用方传入 true 时跳过实际执行，仅返回渲染结果
const SkillDryRunArg = "dry_run"

// 默认 skill 审批超时
const skillApprovalTimeout = 10 * time.Minute

// shellFamilyExecutors 是基于本地或 SSH shell 的执行器集合
var shellFamilyExecutors = map[string]bool{
	ExecutorShell:     true,
	ExecutorKubectl:   true,
	ExecutorHelm:      true,
	ExecutorTerraform: true,
}

// SkillConfig 技能配置（前端定义或内置）
type SkillConfig struct {
	Name        string           `json:"name" yaml:"name"`
	Description string           `json:"description" yaml:"description"`
	Category    string           `json:"category" yaml:"category"`
	Parameters  []SkillParameter `json:"parameters" yaml:"parameters"`
	Executor    SkillExecutor    `json:"executor" yaml:"executor"`
	Tags        []string         `json:"tags,omitempty" yaml:"tags,omitempty"`
	Version     string           `json:"version,omitempty" yaml:"version,omitempty"`
	IsBuiltin   bool             `json:"isBuiltin" yaml:"isBuiltin"`

	// SourceFile 仅由 LoadSkillsFromDir 设置：指向 skills 目录里加载该 skill 的文件绝对路径。
	// 内置 skill 留空；前端 Web 编辑器据此知道某 skill 是否可读取原始 YAML 文件。
	// 不持久化到 YAML（json/yaml 标签都用 "-"），避免回写文件时把这个内部状态写进去。
	SourceFile string `json:"-" yaml:"-"`

	// ApprovalPolicy 控制 skill 级审批：
	//   none       (默认) — 不强制 skill 级审批
	//   always     — 每次执行前必须审批
	//   risk_based — 仅当评估结果 ≥ medium（含 RiskOverride）时审批
	ApprovalPolicy string `json:"approvalPolicy,omitempty" yaml:"approvalPolicy,omitempty"`

	// RiskOverride 强制覆盖风险评估器的判定（low/medium/high/critical）。
	// 用于明知某 skill 业务上即使命令本身不匹配规则也属高危的场景。
	RiskOverride string `json:"riskOverride,omitempty" yaml:"riskOverride,omitempty"`

	// Outputs 声明该 skill 执行后要从 stdout/stderr/exit_code 抽取的命名变量。
	// 结果挂在 ExecResult.Outputs 上，供 pre/post hooks（P1-2）与 skill chain 消费。
	// 详见 pkg/tools/skill_outputs.go。
	Outputs []SkillOutput `json:"outputs,omitempty" yaml:"outputs,omitempty"`

	// Idempotent 声明该 skill 多次执行结果等价（可安全重跑）。
	// 当配合 Check 时，Check 退出码 0 表示"目标状态已就绪"，主步骤被短路；
	// 否则正常执行主步骤。仅声明 Idempotent=true 但不配 Check 也合法（约定语义）。
	// 注意：Check 不为空时必须 Idempotent=true，否则视为配置错误（拒绝加载）。
	Idempotent bool `json:"idempotent,omitempty" yaml:"idempotent,omitempty"`

	// Check 是一个可选的前置幂等性探测命令。仅当 Idempotent=true 时有效。
	// 退出码 0 → "已在目标状态"，跳过主步骤（也跳过 PostHooks）；
	// 非 0 / 超时 / 渲染失败 → "需要执行"，继续走主步骤（fail-open，宁可重跑也不漏）。
	// Check 命令模板和主步骤共享参数；走和主步骤一致的本地 / SSH 通道。
	// dry-run 模式下：Check 仍然执行（只读），但短路时不计入 dry_run 状态。
	Check *SkillCheck `json:"check,omitempty" yaml:"check,omitempty"`

	// PreHooks 在主步骤前依次执行（任一失败 → 跳过主步骤与 PostHooks，仍跑 OnFailure）
	PreHooks []SkillHookRef `json:"preHooks,omitempty" yaml:"preHooks,omitempty"`
	// PostHooks 在主步骤成功后依次执行（任一失败 → 跑 OnFailure）
	PostHooks []SkillHookRef `json:"postHooks,omitempty" yaml:"postHooks,omitempty"`
	// OnFailure 在 pre/main/post 任一阶段失败时依次执行；用于回滚 / 告警
	OnFailure []SkillHookRef `json:"onFailure,omitempty" yaml:"onFailure,omitempty"`
}

// SkillCheck 幂等性前置探测命令。
// 走 shell 通道（本地或 SSH，与主 executor 一致），独立于主步骤的 type，
// 但只接受 shell-like 命令——不支持 type=http 的 skill 用 HTTP 做 Check。
//
// 默认超时 15 秒。Check 必须是纯只读、无副作用的命令（如 kubectl get / helm status）。
type SkillCheck struct {
	Command string `json:"command" yaml:"command"`
	Timeout int    `json:"timeout,omitempty" yaml:"timeout,omitempty"` // 秒，默认 15
}

// SkillParameter 技能参数定义
type SkillParameter struct {
	Name        string      `json:"name" yaml:"name"`
	Type        string      `json:"type" yaml:"type"` // "string"|"integer"|"number"|"boolean"
	Description string      `json:"description" yaml:"description"`
	Required    bool        `json:"required" yaml:"required"`
	Default     interface{} `json:"default,omitempty" yaml:"default,omitempty"`
	Enum        []string    `json:"enum,omitempty" yaml:"enum,omitempty"`
}

// SkillExecutor 技能执行器配置。
// Type 决定底层执行通道：
//   - shell:     bash -c <Command>            （本地或 SSH）
//   - kubectl:   bash -c <Command>            注入 KUBECONFIG，校验前缀
//   - helm:      bash -c <Command>            注入 KUBECONFIG，校验前缀
//   - terraform: bash -c <Command>            校验前缀，依赖 WorkDir
//   - http:      使用 net/http 请求，shell 字段被忽略
//
// 空 Type 视为 shell（向后兼容）。
type SkillExecutor struct {
	Type    string `json:"type" yaml:"type"`
	Command string `json:"command,omitempty" yaml:"command,omitempty"` // shell 系列：命令模板
	Timeout int    `json:"timeout" yaml:"timeout"`                     // 秒，默认 60
	WorkDir string `json:"workDir,omitempty" yaml:"workDir,omitempty"`

	// HTTP 执行器专用字段（其他类型忽略）
	Method  string            `json:"method,omitempty" yaml:"method,omitempty"`   // GET/POST/PUT/DELETE/PATCH
	URL     string            `json:"url,omitempty" yaml:"url,omitempty"`         // 模板
	Headers map[string]string `json:"headers,omitempty" yaml:"headers,omitempty"` // 值为模板
	Body    string            `json:"body,omitempty" yaml:"body,omitempty"`       // 模板

	// Env 是注入到子进程的额外环境变量。
	// 用途：把第三方 CLI / OpenAPI 所需的凭据从 skill 模板里隔离出来，
	// 通过 secret://<backend>/<key> URI 在运行时解引用，避免明文落到 git。
	//
	// 注入顺序：当前进程 env > Env 列表（后者覆盖前者）；
	// 值若以 "secret://" 开头会被解析为对应后端的明文，否则作为字面量注入。
	// 详见 pkg/secrets/。
	Env []SkillEnv `json:"env,omitempty" yaml:"env,omitempty"`
}

// SkillEnv 单条环境变量声明。
// 同一 skill 中 Name 唯一；Value 支持 secret:// URI 或字面量。
type SkillEnv struct {
	Name  string `json:"name" yaml:"name"`
	Value string `json:"value" yaml:"value"`
}

// SkillTool 实现 tools.Tool 接口
type SkillTool struct {
	config SkillConfig
}

// NewSkillTool 创建 SkillTool 实例
func NewSkillTool(config SkillConfig) (*SkillTool, error) {
	if config.Name == "" {
		return nil, fmt.Errorf("skill name cannot be empty")
	}

	// Type 默认 shell，保持向后兼容
	if config.Executor.Type == "" {
		config.Executor.Type = ExecutorShell
	}
	config.Executor.Type = strings.ToLower(config.Executor.Type)

	if config.Executor.Timeout <= 0 {
		config.Executor.Timeout = 60
	}

	switch config.ApprovalPolicy {
	case "", ApprovalPolicyNone:
		config.ApprovalPolicy = ApprovalPolicyNone
	case ApprovalPolicyAlways, ApprovalPolicyRiskBased:
		// ok
	default:
		return nil, fmt.Errorf("skill %q: unsupported approvalPolicy %q (allowed: none, always, risk_based)", config.Name, config.ApprovalPolicy)
	}

	if config.RiskOverride != "" {
		switch security.RiskLevel(strings.ToLower(config.RiskOverride)) {
		case security.RiskLow, security.RiskMedium, security.RiskHigh, security.RiskCritical:
			config.RiskOverride = strings.ToLower(config.RiskOverride)
		default:
			return nil, fmt.Errorf("skill %q: unsupported riskOverride %q (allowed: low, medium, high, critical)", config.Name, config.RiskOverride)
		}
	}

	switch config.Executor.Type {
	case ExecutorShell, ExecutorKubectl, ExecutorHelm, ExecutorTerraform:
		if config.Executor.Command == "" {
			return nil, fmt.Errorf("skill %q: executor type %q requires non-empty command", config.Name, config.Executor.Type)
		}
		if _, err := template.New("validate").Parse(config.Executor.Command); err != nil {
			return nil, fmt.Errorf("skill %q: invalid command template: %w", config.Name, err)
		}
	case ExecutorHTTP:
		if config.Executor.URL == "" {
			return nil, fmt.Errorf("skill %q: http executor requires url field", config.Name)
		}
		if config.Executor.Method == "" {
			config.Executor.Method = "GET"
		}
		config.Executor.Method = strings.ToUpper(config.Executor.Method)
		if _, err := template.New("validate-url").Parse(config.Executor.URL); err != nil {
			return nil, fmt.Errorf("skill %q: invalid url template: %w", config.Name, err)
		}
		if config.Executor.Body != "" {
			if _, err := template.New("validate-body").Parse(config.Executor.Body); err != nil {
				return nil, fmt.Errorf("skill %q: invalid body template: %w", config.Name, err)
			}
		}
		for hk, hv := range config.Executor.Headers {
			if _, err := template.New("validate-header").Parse(hv); err != nil {
				return nil, fmt.Errorf("skill %q: invalid header %q template: %w", config.Name, hk, err)
			}
		}
	default:
		return nil, fmt.Errorf("skill %q: unsupported executor type %q (allowed: shell, kubectl, helm, terraform, http)", config.Name, config.Executor.Type)
	}

	normalized, err := validateOutputs(config.Name, config.Outputs)
	if err != nil {
		return nil, err
	}
	config.Outputs = normalized

	// 幂等性 + Check 校验：
	//   Check 必须搭配 Idempotent=true（避免 "Check 通过但实际可能不幂等" 的语义陷阱）
	//   Check.Command 不能为空、必须能解析为合法模板
	//   Check.Timeout <= 0 时回填 15s 默认值
	if config.Check != nil {
		if !config.Idempotent {
			return nil, fmt.Errorf("skill %q: check 仅在 idempotent=true 时有效（当前 idempotent=false）", config.Name)
		}
		if strings.TrimSpace(config.Check.Command) == "" {
			return nil, fmt.Errorf("skill %q: check.command 不能为空", config.Name)
		}
		if _, err := template.New("validate-check").Parse(config.Check.Command); err != nil {
			return nil, fmt.Errorf("skill %q: 无效的 check.command 模板: %w", config.Name, err)
		}
		if config.Check.Timeout <= 0 {
			config.Check.Timeout = 15
		}
	}

	if err := validateHookRefs(config.Name, "preHooks", config.PreHooks); err != nil {
		return nil, err
	}
	if err := validateHookRefs(config.Name, "postHooks", config.PostHooks); err != nil {
		return nil, err
	}
	if err := validateHookRefs(config.Name, "onFailure", config.OnFailure); err != nil {
		return nil, err
	}

	return &SkillTool{config: config}, nil
}

func (t *SkillTool) Name() string {
	return t.config.Name
}

func (t *SkillTool) Description() string {
	return t.config.Description
}

// Config 返回 skill 的配置副本（值类型，调用方修改不影响 SkillTool 内部）。
// 暴露给测试 / 管理面观测；不希望被生产代码用来改 skill。
func (t *SkillTool) Config() SkillConfig {
	return t.config
}

// FunctionDefinition 将 SkillConfig.Parameters 转换为 gollm.FunctionDefinition
func (t *SkillTool) FunctionDefinition() *gollm.FunctionDefinition {
	properties := make(map[string]*gollm.Schema)
	var required []string

	for _, p := range t.config.Parameters {
		schema := &gollm.Schema{
			Type:        toGollmType(p.Type),
			Description: p.Description,
		}
		properties[p.Name] = schema
		if p.Required {
			required = append(required, p.Name)
		}
	}

	// 元参数：dry_run。所有 skill 都自动接受，由 SkillTool.Run 拦截
	if _, exists := properties[SkillDryRunArg]; !exists {
		properties[SkillDryRunArg] = &gollm.Schema{
			Type:        gollm.TypeBoolean,
			Description: "dry-run 模式：仅渲染并校验命令，不真正执行。审计日志会记录 status=dry_run。",
		}
	}

	return &gollm.FunctionDefinition{
		Name:        t.config.Name,
		Description: t.config.Description,
		Parameters: &gollm.Schema{
			Type:       gollm.TypeObject,
			Properties: properties,
			Required:   required,
		},
	}
}

// Run 执行技能
func (t *SkillTool) Run(ctx context.Context, args map[string]any) (any, error) {
	klog.V(2).Infof("[SkillTool] 执行技能 %s, type=%s args=%v", t.config.Name, t.config.Executor.Type, args)

	// 把当前 skill 名压入调用栈，hook 解析时用于循环检测
	ctx = pushSkillCall(ctx, t.config.Name)

	dryRun := isDryRun(args)
	resolvedArgs := t.resolveDefaults(args)
	delete(resolvedArgs, SkillDryRunArg)
	auditor := security.NewAuditLogger(security.GetConfigManager())

	start := time.Now()
	var result any
	var err error
	// 无任何 hook → 走快速路径（向后兼容、零开销）
	if len(t.config.PreHooks) == 0 && len(t.config.PostHooks) == 0 && len(t.config.OnFailure) == 0 {
		result, err = t.runMain(ctx, resolvedArgs, auditor, dryRun)
	} else {
		result, err = t.runWithHooks(ctx, args, resolvedArgs, auditor, dryRun)
	}

	// Self-improving Milestone A：把执行结果落到 outcomes/ 供 Recall/Reflect/Patch 复用。
	// best-effort：capturer 不存在则跳过；写失败仅 klog 一行，不影响主流程返回。
	t.captureOutcome(ctx, args, result, err, start, dryRun)

	return result, err
}

// captureOutcome 是 self-improving Milestone A 的 hook。
// 在每次 skill 执行后被 Run 调用，把 (skill, args, exit_code, stderr_tail, status) 写到 outcomes。
// 调用方失败不阻塞主流程——这是观察通道，不是关键路径。
func (t *SkillTool) captureOutcome(ctx context.Context, args map[string]any, result any, runErr error, start time.Time, dryRun bool) {
	capturer := improve.CapturerFromContext(ctx)
	if capturer == nil {
		return // 未开启该功能
	}
	o := &improve.Outcome{
		Timestamp:  start,
		Actor:      actorSubject(ctx),
		SkillName:  t.config.Name,
		Args:       args,
		DryRun:     dryRun,
		DurationMs: time.Since(start).Milliseconds(),
	}
	if er, ok := result.(*ExecResult); ok && er != nil {
		o.ExitCode = er.ExitCode
		o.Skipped = er.Skipped
		o.StdoutTail = er.Stdout
		o.StderrTail = er.Stderr
		if er.Error != "" {
			o.Error = er.Error
		}
	}
	if runErr != nil {
		// 主流程 error 优先级最高
		o.Error = runErr.Error()
	}
	if err := capturer.Capture(ctx, o); err != nil {
		klog.V(1).Infof("[SkillTool] outcome capture 失败（不影响主流程）：skill=%s err=%v", t.config.Name, err)
	}
}

// runMain 执行主步骤（仅根据执行器类型分发，不涉及 hook）。
func (t *SkillTool) runMain(ctx context.Context, resolvedArgs map[string]any, auditor *security.AuditLogger, dryRun bool) (any, error) {
	if shellFamilyExecutors[t.config.Executor.Type] {
		return t.runShellFamily(ctx, resolvedArgs, auditor, dryRun)
	}
	if t.config.Executor.Type == ExecutorHTTP {
		return t.runHTTP(ctx, resolvedArgs, auditor, dryRun)
	}
	return &ExecResult{
		Error: fmt.Sprintf("不支持的执行器类型: %s", t.config.Executor.Type),
	}, nil
}

// runWithHooks 在主步骤外裹一层 pre/post/on_failure 编排。
// 失败语义：pre 失败 → 跳过 main 与 post，跑 on_failure → 返回结果（顶层 Error 表明失败阶段）
//          main 失败 → 跳过 post，跑 on_failure → 顶层字段保留 main 的错误
//          post 失败 → 跑 on_failure → 顶层 Error 标注 post 失败
func (t *SkillTool) runWithHooks(ctx context.Context, originalArgs map[string]any, resolvedArgs map[string]any, auditor *security.AuditLogger, dryRun bool) (any, error) {
	state := newChainState(originalArgs)

	// --- pre-hooks ---
	if idx, err := runHooks(ctx, t.config.Name, "pre", t.config.PreHooks, state, dryRun); err != nil {
		klog.Warningf("[SkillTool] pre-hook[%d] 失败：%v", idx, err)
		result := &ExecResult{
			Command: fmt.Sprintf("skill:%s", t.config.Name),
			Error:   fmt.Sprintf("pre-hook[%d] 失败: %v", idx, err),
		}
		t.runOnFailure(ctx, state, dryRun)
		result.Steps = finalizeSteps(state)
		return result, nil
	}

	// --- main ---
	rawMain, mainErr := t.runMain(ctx, resolvedArgs, auditor, dryRun)
	mainResult, _ := rawMain.(*ExecResult)
	if mainResult == nil {
		mainResult = &ExecResult{Error: "主步骤返回了非 *ExecResult 类型"}
		if mainErr != nil {
			mainResult.Error = mainErr.Error()
		}
	}
	state.recordStep(MainStepName, summarizeStep("main", t.config.Name, rawMain, mainErr))

	mainFailed := mainErr != nil || mainResult.Error != "" || mainResult.ExitCode != 0
	if mainFailed {
		klog.Warningf("[SkillTool] 主步骤失败：skill=%s error=%q exit=%d", t.config.Name, mainResult.Error, mainResult.ExitCode)
		t.runOnFailure(ctx, state, dryRun)
		mainResult.Steps = finalizeSteps(state)
		return mainResult, mainErr
	}

	// --- post-hooks ---
	if idx, err := runHooks(ctx, t.config.Name, "post", t.config.PostHooks, state, dryRun); err != nil {
		klog.Warningf("[SkillTool] post-hook[%d] 失败：%v", idx, err)
		// 主步骤已成功；把 post 失败信息加到顶层 Error，但保留 stdout 等
		if mainResult.Error == "" {
			mainResult.Error = fmt.Sprintf("post-hook[%d] 失败: %v", idx, err)
		} else {
			mainResult.Error += fmt.Sprintf("; post-hook[%d] 失败: %v", idx, err)
		}
		t.runOnFailure(ctx, state, dryRun)
	}

	mainResult.Steps = finalizeSteps(state)
	return mainResult, nil
}

// runOnFailure 不短路：onFailure 链中的失败只记日志，不影响最终返回结果。
// 这条链是补偿型操作（回滚、告警），后续失败"再失败"也只能日志告警。
func (t *SkillTool) runOnFailure(ctx context.Context, state *chainState, dryRun bool) {
	if len(t.config.OnFailure) == 0 {
		return
	}
	klog.Infof("[SkillTool] 触发 onFailure 链：skill=%s hooks=%d", t.config.Name, len(t.config.OnFailure))
	if idx, err := runHooks(ctx, t.config.Name, "on_failure", t.config.OnFailure, state, dryRun); err != nil {
		klog.Warningf("[SkillTool] onFailure[%d] 自身失败：%v", idx, err)
	}
}

// isDryRun 解析 dry_run 元参数，宽容地接受 bool / "true" / "1" 等输入
func isDryRun(args map[string]any) bool {
	v, ok := args[SkillDryRunArg]
	if !ok {
		return false
	}
	switch x := v.(type) {
	case bool:
		return x
	case string:
		s := strings.ToLower(strings.TrimSpace(x))
		return s == "true" || s == "1" || s == "yes" || s == "on"
	default:
		return false
	}
}

// runShellFamily 处理 shell/kubectl/helm/terraform 四类基于 shell 的执行器
func (t *SkillTool) runShellFamily(ctx context.Context, resolvedArgs map[string]any, auditor *security.AuditLogger, dryRun bool) (any, error) {
	command, err := t.renderCommand(resolvedArgs)
	if err != nil {
		return &ExecResult{
			Command: t.config.Executor.Command,
			Error:   fmt.Sprintf("命令模板渲染失败: %v", err),
		}, nil
	}

	klog.V(2).Infof("[SkillTool] 渲染后命令: %s", command)

	if err := validateExecutorPrefix(t.config.Executor.Type, command); err != nil {
		auditor.LogCommand(actorSubject(ctx), command, "rejected", false)
		return &ExecResult{Command: command, Error: err.Error()}, nil
	}

	validator := security.NewCommandValidator(security.GetConfigManager())
	if err := validator.ValidateCommand(command); err != nil {
		klog.Warningf("[SkillTool] 命令安全验证失败: %v", err)
		return &ExecResult{Command: command, Error: fmt.Sprintf("安全验证失败: %v", err)}, nil
	}

	// 幂等性预检：在 dry-run / approval 之前评估。
	// 如果 Check 返回退出码 0，主步骤被短路（已在目标状态），
	// 此时也不需要 approval —— 不打扰用户、不打扰审批人。
	if t.config.Idempotent && t.config.Check != nil {
		passed, checkDetail := t.runIdempotentCheck(ctx, resolvedArgs)
		if passed {
			auditor.LogCommand(actorSubject(ctx), command, "skipped_idempotent", true)
			klog.Infof("[SkillTool] 幂等性 Check 通过：skill=%s 跳过主步骤", t.config.Name)
			return &ExecResult{
				Command: command,
				Stdout:  fmt.Sprintf("[idempotent] check 通过，已在目标状态，跳过主步骤。\ncheck: %s", checkDetail),
				Skipped: true,
			}, nil
		}
	}

	if dryRun {
		auditor.LogCommand(actorSubject(ctx), command, "dry_run", true)
		klog.Infof("[SkillTool] dry-run 模式：跳过执行 skill=%s command=%s", t.config.Name, command)
		return &ExecResult{
			Command: command,
			Stdout:  fmt.Sprintf("[dry-run] 将执行: %s", command),
			DryRun:  true,
		}, nil
	}

	if denied, reason := t.gateApproval(ctx, command); denied {
		auditor.LogCommand(actorSubject(ctx), command, "rejected", false)
		return &ExecResult{Command: command, Error: fmt.Sprintf("审批未通过: %s", reason)}, nil
	}

	timeout := t.config.Executor.Timeout
	workDir := t.config.Executor.WorkDir
	if workDir == "" {
		if wdVal := ctx.Value(WorkDirKey); wdVal != nil {
			if s, ok := wdVal.(string); ok {
				workDir = s
			}
		}
	}

	envInject := t.envForExecutor(ctx)

	hostConfig, _ := ctx.Value(HostConfigKey).(*ssh.HostConfig)
	sshPool, _ := ctx.Value(SSHPoolKey).(*ssh.Pool)
	var result *ExecResult
	if hostConfig != nil && sshPool != nil {
		result, err = runShellRemote(ctx, hostConfig, sshPool, command, envInject, workDir, timeout)
	} else {
		result, err = runShellLocal(ctx, command, envInject, workDir, timeout)
	}
	if err != nil {
		auditor.LogCommand(actorSubject(ctx), command, "failed", false)
		return nil, err
	}
	if result.ExitCode == 0 && result.Error == "" {
		auditor.LogCommand(actorSubject(ctx), command, "success", true)
	} else {
		auditor.LogCommand(actorSubject(ctx), command, "failed", false)
	}
	applyOutputs(result, t.config.Outputs)
	return result, nil
}

// gateApproval 根据 skill 级 ApprovalPolicy + RiskOverride 决定是否阻塞等待审批。
// 返回 (denied, reason)：denied=true 表示未通过审批应当中止执行。
func (t *SkillTool) gateApproval(ctx context.Context, command string) (bool, string) {
	if t.config.ApprovalPolicy == "" || t.config.ApprovalPolicy == ApprovalPolicyNone {
		return false, ""
	}

	// 评估风险（用于 risk_based 路径，也用于审批弹窗附带说明）
	assessment := security.AssessCommandRisk(command)
	if t.config.RiskOverride != "" {
		assessment = &security.RiskAssessment{
			Level:       security.RiskLevel(t.config.RiskOverride),
			Description: fmt.Sprintf("skill 强制覆盖风险等级为 %s", t.config.RiskOverride),
			Pattern:     "(skill RiskOverride)",
		}
	}

	switch t.config.ApprovalPolicy {
	case ApprovalPolicyRiskBased:
		if !assessment.NeedsApproval() {
			return false, ""
		}
	case ApprovalPolicyAlways:
		// always 路径必走审批，下面继续
	default:
		return false, ""
	}

	approvalID := fmt.Sprintf("skill_%s_%d", t.config.Name, time.Now().UnixNano())
	desc := fmt.Sprintf("skill=%s policy=%s risk=%s — %s",
		t.config.Name, t.config.ApprovalPolicy, assessment.Level, assessment.Description)
	if a := journal.ActorFromContext(ctx); a != nil && a.Subject != "" {
		desc = fmt.Sprintf("[actor=%s] %s", a.Subject, desc)
	}

	klog.Infof("🔐 [SkillTool] 等待审批：skill=%s policy=%s risk=%s",
		t.config.Name, t.config.ApprovalPolicy, assessment.Level)

	resp, err := approval.GetManager().RequestApproval(approvalID, command, desc, t.config.Name, skillApprovalTimeout)
	if err != nil {
		return true, err.Error()
	}
	if !resp.Approved {
		reason := resp.Reason
		if reason == "" {
			reason = "用户拒绝执行"
		}
		return true, reason
	}
	return false, ""
}

// envForExecutor 根据 executor 类型决定要注入的环境变量。
// 顺序：先注入 executor 类型内置项（KUBECONFIG 等），再叠加 skill 自定义的 Env，
// 其中 value 以 secret:// 起头的会被 secrets.Default() 解引用。
// 解析失败的条目会跳过并打 warning，避免因为一个 secret 配置错把整条 skill 弄挂。
func (t *SkillTool) envForExecutor(ctx context.Context) map[string]string {
	env := map[string]string{}
	if t.config.Executor.Type == ExecutorKubectl || t.config.Executor.Type == ExecutorHelm {
		if kc, ok := ctx.Value(KubeconfigKey).(string); ok && kc != "" {
			env["KUBECONFIG"] = kc
		}
	}
	if len(t.config.Executor.Env) == 0 {
		return env
	}
	for _, e := range t.config.Executor.Env {
		if strings.TrimSpace(e.Name) == "" {
			continue
		}
		val, err := resolveSecretValue(ctx, e.Value)
		if err != nil {
			klog.Warningf("[Skill %s] env %s 解析失败，跳过: %v", t.config.Name, e.Name, err)
			continue
		}
		env[e.Name] = val
	}
	return env
}

// validateExecutorPrefix 校验渲染后的命令是否以正确的工具名开头，
// 防止例如 kubectl 类型的 skill 模板被改写为 rm -rf 之类的危险命令绕过类型策略
func validateExecutorPrefix(executorType, command string) error {
	expected := ""
	switch executorType {
	case ExecutorKubectl:
		expected = "kubectl"
	case ExecutorHelm:
		expected = "helm"
	case ExecutorTerraform:
		expected = "terraform"
	default:
		return nil
	}
	trimmed := strings.TrimSpace(command)
	if trimmed == "" {
		return fmt.Errorf("%s 类型 skill 渲染后命令为空", executorType)
	}
	first := strings.Fields(trimmed)[0]
	// 允许形如 "KUBECONFIG=... kubectl get ..." 的环境变量前缀
	for strings.Contains(first, "=") {
		fields := strings.Fields(trimmed)
		if len(fields) < 2 {
			break
		}
		fields = fields[1:]
		trimmed = strings.Join(fields, " ")
		first = fields[0]
	}
	if first != expected {
		return fmt.Errorf("%s 类型 skill 命令必须以 %q 开头，实际首词: %q", executorType, expected, first)
	}
	return nil
}

// IsInteractive 技能不是交互式的
func (t *SkillTool) IsInteractive(args map[string]any) (bool, error) {
	return false, nil
}

// CheckModifiesResource 保守返回 unknown
func (t *SkillTool) CheckModifiesResource(args map[string]any) string {
	return "unknown"
}

// resolveDefaults 将默认值填充到未提供的参数中
func (t *SkillTool) resolveDefaults(args map[string]any) map[string]any {
	resolved := make(map[string]any)
	// 先填充默认值
	for _, p := range t.config.Parameters {
		if p.Default != nil {
			resolved[p.Name] = p.Default
		}
	}
	// 用实际参数覆盖
	for k, v := range args {
		resolved[k] = v
	}
	return resolved
}

// renderCommand 使用 text/template 渲染命令并转义参数防止注入
func (t *SkillTool) renderCommand(args map[string]any) (string, error) {
	// 对字符串参数做 shell 转义
	safeArgs := make(map[string]any)
	for k, v := range args {
		switch val := v.(type) {
		case string:
			safeArgs[k] = shellQuote(val)
		default:
			safeArgs[k] = v
		}
	}

	funcMap := template.FuncMap{
		"gt": func(a, b interface{}) bool {
			switch av := a.(type) {
			case int:
				if bv, ok := b.(int); ok {
					return av > bv
				}
			case float64:
				if bv, ok := b.(float64); ok {
					return av > bv
				}
				if bv, ok := b.(int); ok {
					return av > float64(bv)
				}
			}
			return false
		},
	}

	tmpl, err := template.New("cmd").Funcs(funcMap).Parse(t.config.Executor.Command)
	if err != nil {
		return "", fmt.Errorf("解析命令模板失败: %w", err)
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, safeArgs); err != nil {
		return "", fmt.Errorf("渲染命令模板失败: %w", err)
	}

	return buf.String(), nil
}

// runIdempotentCheck 执行 SkillConfig.Check 命令，返回 (短路？, 命令简述)。
//
// 语义：
//   - 渲染失败 / 准备失败 / 安全校验失败 → 返回 false（走正常路径），打 warning
//   - Check 命令本地或 SSH 执行，环境变量与主 executor 一致（KUBECONFIG 等）
//   - 退出码 0 → true（已在目标状态，短路）
//   - 任何非 0 退出码 / 超时 / 进程错误 → false（fail-open，宁可重跑也不漏）
//
// 不写 audit："check passed/failed" 不算用户级动作，只打日志。
// 主步骤的短路决策会由调用侧记一条 "skipped_idempotent" 审计。
func (t *SkillTool) runIdempotentCheck(ctx context.Context, resolvedArgs map[string]any) (bool, string) {
	checkCmd, err := renderTemplateString("check", t.config.Check.Command, t.shellQuoteArgs(resolvedArgs))
	if err != nil {
		klog.Warningf("[SkillTool] check 模板渲染失败 skill=%s: %v", t.config.Name, err)
		return false, fmt.Sprintf("check 模板渲染失败: %v", err)
	}

	// Check 跑在和主步骤同样的通道（本地 / SSH），并复用 envForExecutor
	// 注入的 KUBECONFIG 等变量。这样 helm_upgrade 的 Check（helm status）
	// 才能命中相同 release 视图。
	envInject := t.envForExecutor(ctx)
	workDir := t.config.Executor.WorkDir
	if workDir == "" {
		if wdVal := ctx.Value(WorkDirKey); wdVal != nil {
			if s, ok := wdVal.(string); ok {
				workDir = s
			}
		}
	}

	hostConfig, _ := ctx.Value(HostConfigKey).(*ssh.HostConfig)
	sshPool, _ := ctx.Value(SSHPoolKey).(*ssh.Pool)
	var result *ExecResult
	if hostConfig != nil && sshPool != nil {
		result, err = runShellRemote(ctx, hostConfig, sshPool, checkCmd, envInject, workDir, t.config.Check.Timeout)
	} else {
		result, err = runShellLocal(ctx, checkCmd, envInject, workDir, t.config.Check.Timeout)
	}
	if err != nil {
		klog.V(2).Infof("[SkillTool] check 执行出错 skill=%s: %v", t.config.Name, err)
		return false, fmt.Sprintf("check 错误: %v", err)
	}
	if result.ExitCode == 0 && result.Error == "" {
		return true, fmt.Sprintf("%s (exit=0)", checkCmd)
	}
	return false, fmt.Sprintf("%s (exit=%d)", checkCmd, result.ExitCode)
}

// shellQuoteArgs 对 args 中的字符串做 shell 转义；和 renderCommand 内部逻辑一致，
// 但提供给 Check 模板复用（renderTemplateString 是单字符串模板入口）。
func (t *SkillTool) shellQuoteArgs(args map[string]any) map[string]any {
	safe := make(map[string]any, len(args))
	for k, v := range args {
		if s, ok := v.(string); ok {
			safe[k] = shellQuote(s)
		} else {
			safe[k] = v
		}
	}
	return safe
}

// shellQuote 安全地转义 shell 参数，防止命令注入
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

// toGollmType 将参数类型字符串映射为 gollm.SchemaType
func toGollmType(t string) gollm.SchemaType {
	switch strings.ToLower(t) {
	case "string":
		return gollm.TypeString
	case "integer":
		return gollm.TypeInteger
	case "number":
		return gollm.TypeNumber
	case "boolean":
		return gollm.TypeBoolean
	default:
		return gollm.TypeString
	}
}
