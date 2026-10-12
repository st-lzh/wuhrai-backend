// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.
//
// 进程内全局指标实例：所有子包通过这里的导出变量埋点，避免在各自包初始化期
// 抢着 NewCounter/NewGauge —— 那样会因导入循环 / 注册时机不确定踩坑。
//
// 命名约定：kubelet_wuhrai_<domain>_<verb>{_total|_seconds|_bytes|_active}
//
// label 谨慎控制：
//   - 路径用 mux 路由模板（无变量段），避免 /api/skills/{name} 的 name 失控；
//   - 工具名直接用注册名（数量可控）；
//   - status code 用整型字符串（200/404/500）；
//   - SSH 主机用 IP:port（同清单内规模可控）。
//
// 所有指标都注册到 metrics.Default() 默认 Registry。

package metrics

// ----- HTTP -----

var (
	// HTTPRequestsTotal HTTP 请求数（按 route/method/status）
	HTTPRequestsTotal = NewCounter(
		Default(),
		"kubelet_wuhrai_http_requests_total",
		"Total number of HTTP requests received.",
		"route", "method", "status",
	)

	// HTTPRequestDuration 请求处理耗时（秒）
	HTTPRequestDuration = NewHistogram(
		Default(),
		"kubelet_wuhrai_http_request_duration_seconds",
		"HTTP request handling duration in seconds.",
		DefaultLatencyBuckets,
		"route", "method",
	)

	// HTTPRequestsInFlight 当前正在处理的请求数
	HTTPRequestsInFlight = NewGauge(
		Default(),
		"kubelet_wuhrai_http_requests_in_flight",
		"Number of HTTP requests currently being served.",
	)
)

// ----- SSH -----

var (
	// SSHConnectionsActive 当前池中活跃连接总数
	SSHConnectionsActive = NewGauge(
		Default(),
		"kubelet_wuhrai_ssh_connections_active",
		"Number of currently active SSH connections in the pool.",
	)

	// SSHDialDuration 新建 SSH 连接耗时（秒），按结果 ok/fail
	SSHDialDuration = NewHistogram(
		Default(),
		"kubelet_wuhrai_ssh_dial_duration_seconds",
		"SSH dial (new connection) latency in seconds.",
		DefaultLatencyBuckets,
		"result",
	)

	// SSHSessionsTotal 已发起的 SSH 会话总数（区分 dial vs reuse）
	SSHSessionsTotal = NewCounter(
		Default(),
		"kubelet_wuhrai_ssh_sessions_total",
		"Total number of SSH session acquisitions (counted at Pool.Get level).",
		"outcome", // "reused" | "dialed" | "error"
	)
)

// ----- Agent -----

var (
	// AgentIterationsTotal agent 主循环迭代次数（按结果 finished/maxiter/error）
	AgentIterationsTotal = NewCounter(
		Default(),
		"kubelet_wuhrai_agent_iterations_total",
		"Total number of agent loop iterations.",
		"outcome",
	)

	// AgentToolCallsTotal 工具调用次数（按 tool name 和结果）
	AgentToolCallsTotal = NewCounter(
		Default(),
		"kubelet_wuhrai_agent_tool_calls_total",
		"Total number of tool calls dispatched by the agent.",
		"tool", "result",
	)

	// AgentContextTokensEstimated 最近一次估算的上下文 token 总数
	AgentContextTokensEstimated = NewGauge(
		Default(),
		"kubelet_wuhrai_agent_context_tokens_estimated",
		"Estimated tokens of the conversation context at the latest decision point.",
	)

	// AgentCompactionEventsTotal compaction 事件计数：applied / stalled / skipped
	AgentCompactionEventsTotal = NewCounter(
		Default(),
		"kubelet_wuhrai_agent_compaction_events_total",
		"Total compaction events emitted by the agent.",
		"outcome", // "applied" | "stalled" | "skipped"
	)

	// AgentTokensSavedByCompaction 累计被 compaction 截掉的 token 数
	AgentTokensSavedByCompaction = NewCounter(
		Default(),
		"kubelet_wuhrai_agent_tokens_saved_by_compaction_total",
		"Cumulative tokens trimmed by context compaction.",
	)
)

// ----- Self-Improving Lesson Loop -----
//
// 这些指标让运维能看到 self-improving 在干啥，不再"半夜跑、白天瞎"。
// 推荐告警：
//   - rate(improve_auto_reflect_runs_total{outcome="error"}[15m]) > 0  → auto-reflect 持续失败
//   - time() - improve_auto_reflect_last_run_timestamp > 2 * interval  → 调度卡死
//   - improve_proposed_active > 50                                     → 提案积压、运维该审了

var (
	// ImproveOutcomesTotal Capturer 落账的 outcome 总数（按 status + skill）
	// 推断失败率：sum(rate(improve_outcomes_total{status="failure"}[5m])) by (skill)
	ImproveOutcomesTotal = NewCounter(
		Default(),
		"kubelet_wuhrai_improve_outcomes_total",
		"Total number of skill outcomes captured by Capturer.",
		"status", "skill",
	)

	// ImproveLessonsActive 当前生效中的 lesson 数量（gauge）
	ImproveLessonsActive = NewGauge(
		Default(),
		"kubelet_wuhrai_improve_lessons_active",
		"Number of approved lessons currently in LessonStore.",
	)

	// ImproveProposedActive 待审批提案数量（gauge，按 status）
	// 用于看积压：improve_proposed_active{status="pending"} > 50 → 告警
	ImproveProposedActive = NewGauge(
		Default(),
		"kubelet_wuhrai_improve_proposed_active",
		"Number of lesson proposals by status (pending/approved/rejected).",
		"status",
	)

	// ImproveAutoReflectRunsTotal auto-reflect 总运行次数（按结果）
	ImproveAutoReflectRunsTotal = NewCounter(
		Default(),
		"kubelet_wuhrai_improve_auto_reflect_runs_total",
		"Total auto-reflect runs triggered by scheduler.",
		"outcome", // "success" | "error"
	)

	// ImproveAutoReflectProposalsAdded auto-reflect 累计新增提案数
	ImproveAutoReflectProposalsAdded = NewCounter(
		Default(),
		"kubelet_wuhrai_improve_auto_reflect_proposals_added_total",
		"Cumulative number of new proposals added by auto-reflect.",
	)

	// ImproveAutoReflectLastRunTimestamp 上次 auto-reflect 跑的 unix 秒
	// 告警：time() - improve_auto_reflect_last_run_timestamp > 2 * interval
	ImproveAutoReflectLastRunTimestamp = NewGauge(
		Default(),
		"kubelet_wuhrai_improve_auto_reflect_last_run_timestamp",
		"Unix timestamp of the last auto-reflect run.",
	)

	// ImproveLessonRecallDuration Recall（lesson 检索）耗时（秒）
	ImproveLessonRecallDuration = NewHistogram(
		Default(),
		"kubelet_wuhrai_improve_lesson_recall_duration_seconds",
		"Latency of LessonStore.Search invocations in seconds.",
		DefaultLatencyBuckets,
	)

	// ImproveLessonRecallHitsTotal 每次 Recall 返回的 lesson 数（counter；命中分母用 Searches）
	// 命中率 = lesson_recall_hits / lesson_recall_searches
	ImproveLessonRecallHitsTotal = NewCounter(
		Default(),
		"kubelet_wuhrai_improve_lesson_recall_hits_total",
		"Total lessons returned across all Search calls (denominator: Searches).",
	)

	// ImproveLessonRecallSearchesTotal Recall 调用次数（命中率的分母）
	ImproveLessonRecallSearchesTotal = NewCounter(
		Default(),
		"kubelet_wuhrai_improve_lesson_recall_searches_total",
		"Total Search invocations on LessonStore.",
	)
)
