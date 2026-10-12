// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package improve

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// SkillPatchProposal 是 D 阶段产出：当某个 (skill, args_signature) 反复失败时，
// 提议对这个 skill 做某种结构调整（加 Check / 加超时 / 收紧 enum / 增 env / ...）。
//
// 设计选择：
//   - 只产出"提案"，不自动修改 skill YAML —— 自动改生产 skill 风险太高
//   - 提案以 JSON 写到 skill_patches/<skill>__<sig>.json，便于：
//     a) 人工审阅后手动改 skill 文件
//     b) 后续接 git PR 自动化（D-extended，不在 MVP 范围）
//
// SuggestedChanges 是一个自由文本描述："建议加一个 PostHook 跑 kubectl rollout status"。
// 由 Patcher 实现按失败模式启发式填写。
type SkillPatchProposal struct {
	ID                string             `json:"id"`
	ProposedAt        time.Time          `json:"proposed_at"`
	SkillName         string             `json:"skill_name"`
	ArgsSignature     string             `json:"args_signature"`
	FailureCount      int                `json:"failure_count"`
	WindowDays        int                `json:"window_days"`
	ExampleStderrs    []string           `json:"example_stderrs,omitempty"`    // 最近几次失败的 stderr 头
	ExampleExitCodes  []int              `json:"example_exit_codes,omitempty"` // 对应 exit_code 序列
	FailureCategory   FailureCategory    `json:"failure_category"`             // 启发式归类
	SuggestedChanges  []SuggestedChange  `json:"suggested_changes"`            // 一条提案可能含多个建议
	EvidenceOutcomeIDs []string          `json:"evidence_outcome_ids,omitempty"`
}

// FailureCategory 启发式失败分类，用于挑合适的 SuggestedChange 模板。
type FailureCategory string

const (
	FailureTimeout     FailureCategory = "timeout"      // stderr 含 timeout / context deadline
	FailurePermission  FailureCategory = "permission"   // 401/403/Forbidden/permission denied
	FailureNotFound    FailureCategory = "not_found"    // not found / NotFound / 404
	FailureImagePull   FailureCategory = "image_pull"   // ImagePullBackOff / ErrImagePull
	FailureValidation  FailureCategory = "validation"   // invalid / validation / required
	FailureRateLimit   FailureCategory = "rate_limit"   // 429 / rate limit / throttle
	FailureNetwork     FailureCategory = "network"      // connection refused / EOF / unreachable
	FailureUnknown     FailureCategory = "unknown"
)

// SuggestedChange 是一条具体的修改建议。
type SuggestedChange struct {
	Field       string `json:"field"`       // "executor.timeout" / "check.command" / "executor.env" 等
	Operation   string `json:"operation"`   // add / increase / restrict / replace
	Rationale   string `json:"rationale"`   // 为什么这么建议
	Suggestion  string `json:"suggestion"`  // 推荐的具体值（自由文本）
}

// classifyFailure 看 stderr 头部猜测失败类型；用于挑模板。
func classifyFailure(stderr string) FailureCategory {
	s := strings.ToLower(stderr)
	switch {
	case strings.Contains(s, "timeout") || strings.Contains(s, "context deadline"):
		return FailureTimeout
	case strings.Contains(s, "imagepullbackoff") || strings.Contains(s, "errimagepull"):
		return FailureImagePull
	case strings.Contains(s, "forbidden") || strings.Contains(s, "401") || strings.Contains(s, "403") || strings.Contains(s, "permission denied"):
		return FailurePermission
	case strings.Contains(s, "not found") || strings.Contains(s, "notfound") || strings.Contains(s, "404"):
		return FailureNotFound
	case strings.Contains(s, "invalid") || strings.Contains(s, "validation") || strings.Contains(s, "required"):
		return FailureValidation
	case strings.Contains(s, "rate limit") || strings.Contains(s, "throttle") || strings.Contains(s, "429"):
		return FailureRateLimit
	case strings.Contains(s, "connection refused") || strings.Contains(s, "no route to host") || strings.Contains(s, "unreachable") || strings.Contains(s, "eof"):
		return FailureNetwork
	default:
		return FailureUnknown
	}
}

// suggestChangesFor 按失败分类返回模板化建议。
// 这是启发式而非智能：覆盖最常见的"加 check / 调超时 / 收紧 args"等。
func suggestChangesFor(cat FailureCategory, sample *Outcome) []SuggestedChange {
	switch cat {
	case FailureTimeout:
		return []SuggestedChange{{
			Field:      "executor.timeout",
			Operation:  "increase",
			Rationale:  "stderr 显示超时；当前超时可能太短",
			Suggestion: "把 timeout 调到当前值的 2 倍，或加 PreHook 先 ping 目标",
		}}
	case FailureImagePull:
		return []SuggestedChange{{
			Field:      "check.command",
			Operation:  "add",
			Rationale:  "ImagePullBackOff 应在执行前先验证镜像存在",
			Suggestion: "加一个 Check 步骤：crane manifest registry/{{.image}} > /dev/null || skopeo inspect ...",
		}}
	case FailurePermission:
		return []SuggestedChange{
			{
				Field:      "executor.env",
				Operation:  "add",
				Rationale:  "权限错误通常是凭据/角色没注入",
				Suggestion: "在 executor.env 加 secret:// URI 引用合适的服务账号 / token；检查 RBAC 角色绑定",
			},
			{
				Field:      "approvalPolicy",
				Operation:  "restrict",
				Rationale:  "频繁的权限失败应该让人卡一道",
				Suggestion: "把 approvalPolicy 改成 always，避免重复打挂 audit log",
			},
		}
	case FailureNotFound:
		return []SuggestedChange{{
			Field:      "check.command",
			Operation:  "add",
			Rationale:  "目标资源不存在时直接退出比报错好",
			Suggestion: "加 Check：kubectl get {{.kind}}/{{.name}} -n {{.namespace}} -o name >/dev/null",
		}}
	case FailureValidation:
		return []SuggestedChange{{
			Field:      "parameters",
			Operation:  "restrict",
			Rationale:  "校验失败说明 LLM 经常传非法参数",
			Suggestion: "把相关 parameter 加上 enum / pattern 校验；或在 description 里给更明确的示例",
		}}
	case FailureRateLimit:
		return []SuggestedChange{{
			Field:      "executor.retry",
			Operation:  "add",
			Rationale:  "rate-limit 应该退避重试而不是失败",
			Suggestion: "加 PreHook：随机 sleep 1-5s；或在 executor 内做指数退避",
		}}
	case FailureNetwork:
		return []SuggestedChange{{
			Field:      "executor.timeout",
			Operation:  "increase",
			Rationale:  "网络抖动建议加超时 + 重试",
			Suggestion: "把 timeout 加倍 + 加 PreHook 跑 nc -z {{.host}} {{.port}}",
		}}
	default:
		return []SuggestedChange{{
			Field:      "general",
			Operation:  "review",
			Rationale:  "无法启发式分类；建议人工查 stderr 决定怎么改",
			Suggestion: "看附带 example_stderrs 决定加 Check / 调超时 / 改参数",
		}}
	}
}

// PatchProposer 检测高频失败签名、产出 SkillPatchProposal。
type PatchProposer struct {
	// MinFailures 触发提案的最低失败次数。默认 3。
	MinFailures int
	// WindowDays 回看时间窗（天）。默认 14。
	WindowDays int
}

// Propose 扫描 Capturer 里 since 之后的 outcome，按 (skill, args_sig) 聚合，
// 失败次数 >= MinFailures 的就生成 SkillPatchProposal。每个 (skill, sig) 最多一条。
func (p *PatchProposer) Propose(ctx context.Context, cap *Capturer) ([]*SkillPatchProposal, error) {
	if cap == nil {
		return nil, fmt.Errorf("Propose: nil capturer")
	}
	minFails := p.MinFailures
	if minFails <= 0 {
		minFails = 3
	}
	windowDays := p.WindowDays
	if windowDays <= 0 {
		windowDays = 14
	}
	since := time.Now().AddDate(0, 0, -windowDays)
	groups, err := cap.FailuresBySignature(since, minFails)
	if err != nil {
		return nil, fmt.Errorf("Propose: read failures: %w", err)
	}
	var out []*SkillPatchProposal
	for sig, fails := range groups {
		// 按时间倒序
		sort.Slice(fails, func(i, j int) bool { return fails[i].Timestamp.After(fails[j].Timestamp) })
		// 用最近一次的 stderr 决定分类（绝大多数同 sig 的失败原因相似）
		category := classifyFailure(fails[0].StderrTail)
		exampleStderrs := make([]string, 0, 3)
		exampleExits := make([]int, 0, 3)
		evidenceIDs := make([]string, 0, len(fails))
		for i, f := range fails {
			if i < 3 {
				head := f.StderrTail
				if len(head) > 200 {
					head = head[:200] + "..."
				}
				exampleStderrs = append(exampleStderrs, head)
				exampleExits = append(exampleExits, f.ExitCode)
			}
			evidenceIDs = append(evidenceIDs, f.Timestamp.UTC().Format(time.RFC3339Nano))
		}
		out = append(out, &SkillPatchProposal{
			ID:                fmt.Sprintf("patch-%s-%s", fails[0].SkillName, sig),
			ProposedAt:        time.Now(),
			SkillName:         fails[0].SkillName,
			ArgsSignature:     sig,
			FailureCount:      len(fails),
			WindowDays:        windowDays,
			ExampleStderrs:    exampleStderrs,
			ExampleExitCodes:  exampleExits,
			FailureCategory:   category,
			SuggestedChanges:  suggestChangesFor(category, fails[0]),
			EvidenceOutcomeIDs: evidenceIDs,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].FailureCount > out[j].FailureCount })
	return out, nil
}

// WriteProposals 把提案以 JSON 形式写到 dir/<skill>__<sig>.json。
// 同 ID 直接覆盖（提案是声明式：内容由失败聚合决定，覆盖天然幂等）。
func WriteProposals(dir string, proposals []*SkillPatchProposal) error {
	if dir == "" {
		return fmt.Errorf("WriteProposals: empty dir")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("mkdir: %w", err)
	}
	for _, p := range proposals {
		name := fmt.Sprintf("%s__%s.json", sanitizeFile(p.SkillName), p.ArgsSignature)
		path := filepath.Join(dir, name)
		b, err := json.MarshalIndent(p, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal %s: %w", p.ID, err)
		}
		if err := os.WriteFile(path, b, 0644); err != nil {
			return fmt.Errorf("write %s: %w", path, err)
		}
	}
	return nil
}

// ReadProposals 从 dir 读所有 patch 提案 JSON 文件。
func ReadProposals(dir string) ([]*SkillPatchProposal, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("readdir %s: %w", dir, err)
	}
	var out []*SkillPatchProposal
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		var p SkillPatchProposal
		if err := json.Unmarshal(b, &p); err != nil {
			continue
		}
		out = append(out, &p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].FailureCount > out[j].FailureCount })
	return out, nil
}

// sanitizeFile 把 skill name 里可能不安全的字符替换成 _，确保是合法文件名片段。
func sanitizeFile(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	return b.String()
}
