// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

// 本文件实现 self-improving Milestone C 的 CLI 入口：
//
//	kubelet-wuhrai lessons reflect   --since 7d   # 复盘最近 N 时间窗的失败 outcome 起草提案
//	kubelet-wuhrai lessons list      [--pending|--all]
//	kubelet-wuhrai lessons show <id>
//	kubelet-wuhrai lessons approve <id> [--actor=alice]
//	kubelet-wuhrai lessons reject  <id> --reason "..." [--actor=alice]
//
// 所有命令共享 --outcomes-dir / --lessons-file / --proposed-file 三个路径标志，
// 默认值跟 backup 命令对齐（${HOME}/.kubelet-wuhrai/...）。

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/st-lzh/kubelet-wuhrai/gollm"
	"github.com/st-lzh/kubelet-wuhrai/pkg/improve"
)

type lessonsCommonOpts struct {
	OutcomesDir  string
	LessonsFile  string
	ProposedFile string
	PatchesDir   string
}

// defaultLessonsHome 返回 self-improving 三件套的默认目录（~/.kubelet-wuhrai/improve/）。
func defaultLessonsHome() string {
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".kubelet-wuhrai", "improve")
}

func (o *lessonsCommonOpts) addFlags(cmd *cobra.Command) {
	home := defaultLessonsHome()
	cmd.PersistentFlags().StringVar(&o.OutcomesDir, "outcomes-dir", filepath.Join(home, "outcomes"),
		"目录：每日 jsonl 形式的 skill outcome 历史（A 阶段产出）")
	cmd.PersistentFlags().StringVar(&o.LessonsFile, "lessons-file", filepath.Join(home, "lessons.json"),
		"文件：审批通过的 lesson 全集（B 阶段检索源）")
	cmd.PersistentFlags().StringVar(&o.ProposedFile, "proposed-file", filepath.Join(home, "proposed.json"),
		"文件：等待审批的 lesson 提案队列（C 阶段产出）")
	cmd.PersistentFlags().StringVar(&o.PatchesDir, "patches-dir", filepath.Join(home, "skill_patches"),
		"目录：skill 自动补丁提案（D 阶段产出；只产建议，不自动改 skill）")
}

// newLessonsCommand 注册 `lessons` 顶层子命令；下面挂 reflect/list/show/approve/reject。
func newLessonsCommand() *cobra.Command {
	opts := &lessonsCommonOpts{}
	cmd := &cobra.Command{
		Use:   "lessons",
		Short: "self-improving lesson 库管理：反思 / 列表 / 审批",
		Long: `管理 self-improving 教训库：从 outcomes/ 反思失败、审批提案、查询当前生效的 lesson。

典型流程：
  kubelet-wuhrai lessons reflect --since 7d        # 让反思器把最近 7 天的失败折叠成提案
  kubelet-wuhrai lessons list --pending             # 看待审批的提案
  kubelet-wuhrai lessons show p-abcd1234            # 看某条提案的完整字段 + 证据
  kubelet-wuhrai lessons approve p-abcd1234         # 批准入库（之后会被 Recall 检索到）
  kubelet-wuhrai lessons reject  p-abcd1234 --reason "太具体不通用"`,
	}
	opts.addFlags(cmd)
	cmd.AddCommand(newLessonsReflectCommand(opts))
	cmd.AddCommand(newLessonsListCommand(opts))
	cmd.AddCommand(newLessonsShowCommand(opts))
	cmd.AddCommand(newLessonsApproveCommand(opts))
	cmd.AddCommand(newLessonsRejectCommand(opts))
	cmd.AddCommand(newLessonsPatchCommand(opts))
	cmd.AddCommand(newLessonsReEmbedCommand(opts))
	return cmd
}

// newLessonsReEmbedCommand 提供 `lessons re-embed`：批量重算所有 lesson 的 embedding。
// 适用场景：切换 embedding 模型（旧向量在新模型空间里失效）。
// 用法：
//
//	kubelet-wuhrai lessons re-embed \
//	  --embedding-base-url https://api.openai.com/v1 \
//	  --embedding-api-key  $OPENAI_API_KEY \
//	  --embedding-model    text-embedding-3-small
func newLessonsReEmbedCommand(common *lessonsCommonOpts) *cobra.Command {
	var baseURL, apiKey, model string
	cmd := &cobra.Command{
		Use:   "re-embed",
		Short: "用新 embedding 模型重算所有 lesson 的向量（切模型时用）",
		RunE: func(cmd *cobra.Command, args []string) error {
			if baseURL == "" || model == "" {
				return fmt.Errorf("--embedding-base-url 和 --embedding-model 必填")
			}
			emb := improve.NewOpenAICompatEmbeddingClient(baseURL, apiKey, model)
			store, err := improve.NewLessonStore(common.LessonsFile, emb)
			if err != nil {
				return err
			}
			store.SetEmbedder(emb)
			rec, skip, err := store.ReEmbedAll(context.Background())
			if err != nil {
				return err
			}
			fmt.Printf("re-embed done: recomputed=%d skipped=%d model=%s\n", rec, skip, model)
			return nil
		},
	}
	cmd.Flags().StringVar(&baseURL, "embedding-base-url", "", "OpenAI 兼容端点（必填）")
	cmd.Flags().StringVar(&apiKey, "embedding-api-key", "", "API key（推荐通过环境变量注入）")
	cmd.Flags().StringVar(&model, "embedding-model", "", "目标 embedding 模型名（必填）")
	return cmd
}

// newLessonsPatchCommand 是 D 阶段：扫高频失败签名 → 起草 skill 补丁提案。
// 子命令：propose / list / show。**不提供 apply**：自动改 skill 太危险，
// 提案以 JSON 落到 patches-dir，由人工 review 后手动改对应 skill YAML。
func newLessonsPatchCommand(common *lessonsCommonOpts) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "patch",
		Short: "skill 自动补丁提案：检测高频失败、起草改 skill 建议",
	}

	var minFails, windowDays int
	proposeCmd := &cobra.Command{
		Use:   "propose",
		Short: "扫 outcomes 高频失败、产出 skill 补丁提案到 --patches-dir",
		RunE: func(cmd *cobra.Command, args []string) error {
			cap, err := improve.NewCapturer(common.OutcomesDir)
			if err != nil {
				return err
			}
			pp := &improve.PatchProposer{MinFailures: minFails, WindowDays: windowDays}
			proposals, err := pp.Propose(context.Background(), cap)
			if err != nil {
				return err
			}
			if err := improve.WriteProposals(common.PatchesDir, proposals); err != nil {
				return err
			}
			fmt.Printf("proposed %d skill patches (min_failures=%d window=%dd) → %s\n",
				len(proposals), minFails, windowDays, common.PatchesDir)
			for _, p := range proposals {
				fmt.Printf("  - %s [%s] %d failures: %d suggestions\n", p.SkillName, p.FailureCategory, p.FailureCount, len(p.SuggestedChanges))
			}
			return nil
		},
	}
	proposeCmd.Flags().IntVar(&minFails, "min-failures", 3, "同 args 签名失败至少这么多次才起草补丁")
	proposeCmd.Flags().IntVar(&windowDays, "window-days", 14, "回看窗口（天）")
	cmd.AddCommand(proposeCmd)

	listCmd := &cobra.Command{
		Use:   "list",
		Short: "列出所有 skill 补丁提案",
		RunE: func(cmd *cobra.Command, args []string) error {
			props, err := improve.ReadProposals(common.PatchesDir)
			if err != nil {
				return err
			}
			fmt.Printf("=== skill 补丁提案（%d 条，按失败次数倒序）===\n", len(props))
			for _, p := range props {
				fmt.Printf("  %s   %-25s  [%s]  %d fails\n", p.ID, p.SkillName, p.FailureCategory, p.FailureCount)
				for _, sc := range p.SuggestedChanges {
					fmt.Printf("      → %s.%s: %s\n", sc.Operation, sc.Field, sc.Suggestion)
				}
			}
			return nil
		},
	}
	cmd.AddCommand(listCmd)

	showCmd := &cobra.Command{
		Use:   "show <id>",
		Short: "展示某条补丁提案的完整 JSON（含失败例证）",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			props, err := improve.ReadProposals(common.PatchesDir)
			if err != nil {
				return err
			}
			for _, p := range props {
				if p.ID == args[0] {
					return json.NewEncoder(os.Stdout).Encode(p)
				}
			}
			return fmt.Errorf("not found: %s", args[0])
		},
	}
	cmd.AddCommand(showCmd)

	return cmd
}

// parseSince 把 "7d" / "24h" / "30m" / "3600s" 解析成 time.Duration。
// 支持 d（天）/ h / m / s 后缀；纯数字按"秒"。
func parseSince(s string) (time.Duration, error) {
	if s == "" {
		return 0, fmt.Errorf("empty since")
	}
	if strings.HasSuffix(s, "d") {
		n, err := strconv.Atoi(strings.TrimSuffix(s, "d"))
		if err != nil {
			return 0, fmt.Errorf("parse days: %w", err)
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	if d, err := time.ParseDuration(s); err == nil {
		return d, nil
	}
	// 纯数字 → 秒
	if n, err := strconv.Atoi(s); err == nil {
		return time.Duration(n) * time.Second, nil
	}
	return 0, fmt.Errorf("unrecognized duration %q (try 7d / 24h / 30m)", s)
}

func newLessonsReflectCommand(common *lessonsCommonOpts) *cobra.Command {
	var sinceStr string
	var minFails int
	// LLM 反思器（可选）
	var useLLM bool
	var llmBaseURL, llmAPIKey, llmModel, llmProvider string
	cmd := &cobra.Command{
		Use:   "reflect",
		Short: "扫描 outcomes 失败记录、生成提案到队列（默认 deterministic；--use-llm 切换 LLM）",
		Long: `把最近一段时间内的失败 outcome 折叠成 lesson 提案进队列。

默认用 DeterministicReflector（模板拼接，零依赖、可离线）。
带 --use-llm 时调外部 LLM 起草人话教训：
  --llm-base-url    OpenAI 兼容 base URL
  --llm-api-key     API key（推荐通过环境变量）
  --llm-model       模型名
  --llm-provider    可选；默认按 base-url 自动；用于走 gollm 内置 provider
LLM 失败自动退化到 deterministic 兜底，单条 LLM 错不影响其他组。`,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := context.Background()
			since, err := parseSince(sinceStr)
			if err != nil {
				return err
			}
			cap, err := improve.NewCapturer(common.OutcomesDir)
			if err != nil {
				return fmt.Errorf("open outcomes: %w", err)
			}
			store, err := improve.NewProposedLessonStore(common.ProposedFile)
			if err != nil {
				return fmt.Errorf("open proposed: %w", err)
			}

			var reflector improve.Reflector = &improve.DeterministicReflector{MinFailures: minFails}
			if useLLM {
				if llmBaseURL == "" || llmModel == "" {
					return fmt.Errorf("--use-llm 时 --llm-base-url 和 --llm-model 必填")
				}
				client, cerr := buildLLMClient(ctx, llmProvider, llmBaseURL, llmAPIKey, llmModel)
				if cerr != nil {
					return fmt.Errorf("build LLM client: %w", cerr)
				}
				defer client.Close()
				reflector = &improve.LLMReflector{
					Client:      client,
					Model:       llmModel,
					MinFailures: minFails,
					Fallback:    &improve.DeterministicReflector{MinFailures: minFails},
				}
			}

			added, skipped, err := improve.RunReflection(ctx, cap, store, reflector, time.Now().Add(-since))
			if err != nil {
				return err
			}
			fmt.Printf("reflection done: added=%d skipped=%d (since=%s, min_fails=%d, llm=%v)\n", added, skipped, sinceStr, minFails, useLLM)
			fmt.Printf("pending queue: %d items\n", len(store.Pending()))
			return nil
		},
	}
	cmd.Flags().StringVar(&sinceStr, "since", "7d", "回看时间窗（7d / 24h / 30m / 600s）")
	cmd.Flags().IntVar(&minFails, "min-failures", 2, "同 args 签名失败至少这么多次才起草提案")
	cmd.Flags().BoolVar(&useLLM, "use-llm", false, "用 LLM 起草人话教训（要 --llm-base-url + --llm-model）")
	cmd.Flags().StringVar(&llmBaseURL, "llm-base-url", "", "LLM API base URL（OpenAI 兼容）")
	cmd.Flags().StringVar(&llmAPIKey, "llm-api-key", "", "LLM API key（建议环境变量注入）")
	cmd.Flags().StringVar(&llmModel, "llm-model", "", "LLM 模型名（如 deepseek-chat / gpt-4o-mini）")
	cmd.Flags().StringVar(&llmProvider, "llm-provider", "openai-compat", "gollm provider 名（openai-compat / openai / deepseek 等）")
	return cmd
}

// buildLLMClient 用 gollm.NewClient 构造 LLM 客户端。
// provider 默认 "openai-compatible" 走 OpenAI 兼容协议（适配大部分国内外厂商）；
// 也可显式传 "deepseek" / "openai" / "qwen" / "gemini" 等使用专属适配器。
func buildLLMClient(ctx context.Context, provider, baseURL, apiKey, model string) (gollm.Client, error) {
	if provider == "" {
		provider = "openai-compatible"
	}
	return gollm.NewClient(ctx, provider,
		gollm.WithAPIKey(apiKey),
		gollm.WithBaseURL(baseURL),
		gollm.WithModel(model),
	)
}

func newLessonsListCommand(common *lessonsCommonOpts) *cobra.Command {
	var pendingOnly, all, jsonOut bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "列出提案队列 / 已生效的 lesson",
		RunE: func(cmd *cobra.Command, args []string) error {
			pStore, err := improve.NewProposedLessonStore(common.ProposedFile)
			if err != nil {
				return err
			}
			lStore, err := improve.NewLessonStore(common.LessonsFile, nil)
			if err != nil {
				return err
			}

			pending := pStore.Pending()
			lessons := lStore.All()

			if jsonOut {
				out := map[string]any{"pending": pending, "lessons": lessons}
				return json.NewEncoder(os.Stdout).Encode(out)
			}

			if !pendingOnly {
				fmt.Printf("=== 生效中的 Lesson（%d 条）===\n", len(lessons))
				for _, l := range lessons {
					fmt.Printf("  [%s] %-25s %s\n", l.Severity, truncate1(l.SkillPattern, 25), truncate1(l.Text, 80))
				}
				fmt.Println()
			}
			fmt.Printf("=== 待审批提案（%d 条）===\n", len(pending))
			for _, p := range pending {
				fmt.Printf("  %s  [%s] %-25s %s\n", p.ID, p.Severity, truncate1(p.SkillPattern, 25), truncate1(p.Text, 80))
			}
			if all {
				fmt.Println()
				fmt.Println("=== 历史已批准/已拒绝 ===")
				for _, p := range pStore.All() {
					if p.Status == improve.ProposedPending {
						continue
					}
					fmt.Printf("  [%s] %s by %s\n", p.Status, p.ID, firstNonEmpty(p.ApprovedBy, p.RejectedBy))
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&pendingOnly, "pending", false, "仅显示待审批")
	cmd.Flags().BoolVar(&all, "all", false, "包含历史已批准/已拒绝条目")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "结构化 JSON 输出（便于脚本消费）")
	return cmd
}

func newLessonsShowCommand(common *lessonsCommonOpts) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "show <id>",
		Short: "展示某条提案/lesson 的完整字段",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := args[0]
			pStore, _ := improve.NewProposedLessonStore(common.ProposedFile)
			if p, ok := pStore.Get(id); ok {
				return json.NewEncoder(os.Stdout).Encode(p)
			}
			lStore, _ := improve.NewLessonStore(common.LessonsFile, nil)
			for _, l := range lStore.All() {
				if l.ID == id {
					return json.NewEncoder(os.Stdout).Encode(l)
				}
			}
			return fmt.Errorf("not found: %s", id)
		},
	}
	return cmd
}

func newLessonsApproveCommand(common *lessonsCommonOpts) *cobra.Command {
	var actor string
	cmd := &cobra.Command{
		Use:   "approve <id>",
		Short: "批准一条提案，写到 LessonStore（之后立刻被 Recall 检索到）",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			pStore, err := improve.NewProposedLessonStore(common.ProposedFile)
			if err != nil {
				return err
			}
			lStore, err := improve.NewLessonStore(common.LessonsFile, nil)
			if err != nil {
				return err
			}
			lesson, err := pStore.Approve(context.Background(), args[0], actor, lStore)
			if err != nil {
				return err
			}
			fmt.Printf("approved: lesson_id=%s skill_pattern=%s severity=%s\n", lesson.ID, lesson.SkillPattern, lesson.Severity)
			return nil
		},
	}
	cmd.Flags().StringVar(&actor, "actor", "cli", "操作人标识，写到审批日志")
	return cmd
}

func newLessonsRejectCommand(common *lessonsCommonOpts) *cobra.Command {
	var actor, reason string
	cmd := &cobra.Command{
		Use:   "reject <id>",
		Short: "拒绝一条提案（防反思器后续重复提）",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if reason == "" {
				return fmt.Errorf("--reason 不能为空")
			}
			pStore, err := improve.NewProposedLessonStore(common.ProposedFile)
			if err != nil {
				return err
			}
			if err := pStore.Reject(args[0], actor, reason); err != nil {
				return err
			}
			fmt.Printf("rejected: id=%s reason=%q\n", args[0], reason)
			return nil
		},
	}
	cmd.Flags().StringVar(&actor, "actor", "cli", "操作人标识")
	cmd.Flags().StringVar(&reason, "reason", "", "拒绝理由（必填）")
	return cmd
}

func truncate1(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}
