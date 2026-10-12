package tools

import (
	"k8s.io/klog/v2"
)

// BuiltinSkills 内置技能列表
var BuiltinSkills = []SkillConfig{
	{
		Name:        "check_disk",
		Description: "检查服务器磁盘使用情况，返回指定路径的磁盘空间和 inode 信息",
		Category:    "monitoring",
		Parameters: []SkillParameter{
			{Name: "path", Type: "string", Description: "要检查的挂载点路径", Required: false, Default: "/"},
		},
		Executor: SkillExecutor{
			Type:    "shell",
			Command: `df -h {{.path}} && echo "---inode---" && df -i {{.path}}`,
			Timeout: 30,
		},
		Tags:      []string{"disk", "monitoring", "storage"},
		IsBuiltin: true,
	},
	{
		Name:        "restart_service",
		Description: "管理系统服务（systemd），支持 restart/start/stop/reload/status 操作",
		Category:    "service",
		Parameters: []SkillParameter{
			{Name: "service_name", Type: "string", Description: "服务名称（如 nginx, docker, sshd）", Required: true},
			{Name: "action", Type: "string", Description: "操作类型: restart, start, stop, reload, status", Required: false, Default: "restart"},
		},
		Executor: SkillExecutor{
			Type:    "shell",
			Command: `sudo systemctl {{.action}} {{.service_name}} && systemctl status {{.service_name}} --no-pager -l`,
			Timeout: 60,
		},
		Tags:      []string{"service", "systemd", "management"},
		IsBuiltin: true,
	},
	{
		Name:        "get_server_status",
		Description: "获取服务器综合状态信息，包括系统信息、CPU 负载、内存使用、磁盘使用和网络连接",
		Category:    "monitoring",
		Parameters: []SkillParameter{
			{Name: "detail_level", Type: "string", Description: "详细程度: summary 或 detailed", Required: false, Default: "summary"},
		},
		Executor: SkillExecutor{
			Type: "shell",
			Command: `echo "=== 系统信息 ===" && uname -a && echo "" && ` +
				`echo "=== CPU 负载 ===" && uptime && echo "" && ` +
				`echo "=== 内存使用 ===" && free -h && echo "" && ` +
				`echo "=== 磁盘使用 ===" && df -h && echo "" && ` +
				`echo "=== 网络监听 ===" && ss -tuln 2>/dev/null || netstat -tuln`,
			Timeout: 30,
		},
		Tags:      []string{"status", "monitoring", "overview"},
		IsBuiltin: true,
	},
	{
		Name:        "check_logs",
		Description: "查看系统或指定服务的 journalctl 日志",
		Category:    "logging",
		Parameters: []SkillParameter{
			{Name: "service_name", Type: "string", Description: "服务名称（留空则查看系统日志）", Required: false, Default: ""},
			{Name: "lines", Type: "integer", Description: "显示最近的行数", Required: false, Default: float64(50)},
			{Name: "since", Type: "string", Description: "时间范围（如 1h, 30min, 1d）", Required: false, Default: "1h"},
		},
		Executor: SkillExecutor{
			Type:    "shell",
			Command: `{{if ne .service_name "''"}}journalctl -u {{.service_name}} --no-pager -n {{.lines}} --since "{{.since}} ago"{{else}}journalctl --no-pager -n {{.lines}} --since "{{.since}} ago"{{end}}`,
			Timeout: 30,
		},
		Tags:      []string{"logs", "journalctl", "debugging"},
		IsBuiltin: true,
	},
	{
		Name:        "check_process",
		Description: "检查进程状态，支持按名称搜索或按资源占用排序查看",
		Category:    "monitoring",
		Parameters: []SkillParameter{
			{Name: "name", Type: "string", Description: "进程名称关键字（留空则按资源排序显示）", Required: false, Default: ""},
			{Name: "sort_by", Type: "string", Description: "排序方式: cpu, mem, pid", Required: false, Default: "cpu"},
			{Name: "top_n", Type: "integer", Description: "显示前 N 个进程", Required: false, Default: float64(10)},
		},
		Executor: SkillExecutor{
			Type:    "shell",
			Command: `{{if ne .name "''"}}ps aux | grep -i {{.name}} | grep -v grep{{else}}ps aux --sort=-%{{.sort_by}} | head -n {{.top_n}}{{end}}`,
			Timeout: 15,
		},
		Tags:      []string{"process", "monitoring", "ps"},
		IsBuiltin: true,
	},
	{
		Name:        "network_diagnostic",
		Description: "网络诊断工具，检测目标地址的连通性和端口可达性",
		Category:    "network",
		Parameters: []SkillParameter{
			{Name: "target", Type: "string", Description: "目标地址（IP 或域名）", Required: true},
			{Name: "port", Type: "integer", Description: "目标端口（0 表示不检测端口，仅 ping）", Required: false, Default: float64(0)},
			{Name: "count", Type: "integer", Description: "ping 次数", Required: false, Default: float64(4)},
		},
		Executor: SkillExecutor{
			Type:    "shell",
			Command: `ping -c {{.count}} {{.target}} 2>&1; echo "---"; {{if gt .port 0}}echo "端口检测: {{.target}}:{{.port}}" && timeout 5 bash -c "echo >/dev/tcp/{{.target}}/{{.port}}" 2>&1 && echo "端口 {{.port}} 开放" || echo "端口 {{.port}} 不可达"{{else}}echo "未指定端口，跳过端口检测"{{end}}`,
			Timeout: 30,
		},
		Tags:      []string{"network", "ping", "port", "diagnostic"},
		IsBuiltin: true,
	},

	// ============= 部署 / K8s 运维 skill（P1-1） =============

	{
		Name:        "kubectl_rollout_status",
		Description: "等待 Kubernetes Deployment / StatefulSet / DaemonSet 滚动更新完成；只读，无审批",
		Category:    "deployment",
		Parameters: []SkillParameter{
			{Name: "namespace", Type: "string", Description: "目标 namespace", Required: true},
			{Name: "kind", Type: "string", Description: "资源类型（deployment / statefulset / daemonset）", Required: false, Default: "deployment", Enum: []string{"deployment", "statefulset", "daemonset"}},
			{Name: "name", Type: "string", Description: "工作负载名称", Required: true},
			{Name: "timeout_secs", Type: "integer", Description: "等待 ready 的最长秒数", Required: false, Default: float64(300)},
		},
		Executor: SkillExecutor{
			Type:    "kubectl",
			Command: `kubectl -n {{.namespace}} rollout status {{.kind}}/{{.name}} --timeout={{.timeout_secs}}s`,
			Timeout: 360,
		},
		Idempotent: true, // 纯只读等待，重跑只是再等一次
		Tags:       []string{"k8s", "deployment", "rollout", "readonly"},
		IsBuiltin:  true,
	},

	{
		Name:        "kubectl_rollout_restart",
		Description: "触发 Deployment 滚动重启（不改镜像，重新拉起所有 Pod）；写操作，risk_based 审批",
		Category:    "deployment",
		Parameters: []SkillParameter{
			{Name: "namespace", Type: "string", Description: "目标 namespace", Required: true},
			{Name: "kind", Type: "string", Description: "资源类型（deployment / statefulset / daemonset）", Required: false, Default: "deployment", Enum: []string{"deployment", "statefulset", "daemonset"}},
			{Name: "name", Type: "string", Description: "工作负载名称", Required: true},
		},
		Executor: SkillExecutor{
			Type:    "kubectl",
			Command: `kubectl -n {{.namespace}} rollout restart {{.kind}}/{{.name}}`,
			Timeout: 60,
		},
		ApprovalPolicy: ApprovalPolicyRiskBased,
		RiskOverride:   "medium",
		Tags:           []string{"k8s", "deployment", "rollout", "restart"},
		IsBuiltin:      true,
	},

	{
		Name:        "helm_upgrade",
		Description: "Helm release 升级；使用 --install --atomic --wait，失败自动回滚；写操作，always 审批。声明 idempotent—— 同 chart 同 values 重跑安全；但默认未配 Check（重跑会触发 no-op 升级，建议显式传不同 version 才执行）。",
		Category:    "deployment",
		Parameters: []SkillParameter{
			{Name: "release", Type: "string", Description: "Helm release 名", Required: true},
			{Name: "chart", Type: "string", Description: "chart 路径或 repo/name", Required: true},
			{Name: "namespace", Type: "string", Description: "目标 namespace", Required: false, Default: "default"},
			{Name: "values_file", Type: "string", Description: "可选 values 文件路径（绝对）", Required: false, Default: ""},
			{Name: "version", Type: "string", Description: "可选 chart 版本（pin）", Required: false, Default: ""},
			{Name: "timeout", Type: "string", Description: "Helm 等待 ready 超时（如 5m, 600s）", Required: false, Default: "5m"},
		},
		Executor: SkillExecutor{
			Type: "helm",
			Command: `helm upgrade --install {{.release}} {{.chart}} --namespace {{.namespace}} --atomic --wait --timeout {{.timeout}}` +
				`{{if ne .values_file "''"}} -f {{.values_file}}{{end}}` +
				`{{if ne .version "''"}} --version {{.version}}{{end}}`,
			Timeout: 600,
		},
		ApprovalPolicy: ApprovalPolicyAlways,
		Idempotent:     true, // 同 chart 同 values 多次升级语义等价（helm 内部用 revision 区分）
		Tags:           []string{"k8s", "helm", "deployment", "upgrade"},
		IsBuiltin:      true,
	},

	{
		Name:        "helm_rollback",
		Description: "把 Helm release 回滚到上一个或指定 revision；写操作，always 审批",
		Category:    "deployment",
		Parameters: []SkillParameter{
			{Name: "release", Type: "string", Description: "Helm release 名", Required: true},
			{Name: "namespace", Type: "string", Description: "release 所在 namespace", Required: false, Default: "default"},
			{Name: "revision", Type: "integer", Description: "目标 revision（0 表示上一个）", Required: false, Default: float64(0)},
			{Name: "timeout", Type: "string", Description: "等待回滚完成超时", Required: false, Default: "5m"},
		},
		Executor: SkillExecutor{
			Type:    "helm",
			Command: `helm rollback {{.release}} {{.revision}} --namespace {{.namespace}} --wait --timeout {{.timeout}}`,
			Timeout: 600,
		},
		ApprovalPolicy: ApprovalPolicyAlways,
		Tags:           []string{"k8s", "helm", "deployment", "rollback"},
		IsBuiltin:      true,
	},

	{
		Name:        "helm_status",
		Description: "查看 Helm release 状态、history 和当前 values；只读，无审批",
		Category:    "deployment",
		Parameters: []SkillParameter{
			{Name: "release", Type: "string", Description: "Helm release 名", Required: true},
			{Name: "namespace", Type: "string", Description: "release 所在 namespace", Required: false, Default: "default"},
		},
		Executor: SkillExecutor{
			Type: "helm",
			Command: `helm status {{.release}} --namespace {{.namespace}} && echo "---history---" && ` +
				`helm history {{.release}} --namespace {{.namespace}}`,
			Timeout: 60,
		},
		Tags:      []string{"k8s", "helm", "readonly"},
		IsBuiltin: true,
	},

	{
		Name:        "ensure_namespace",
		Description: "确保 Kubernetes namespace 存在；幂等：已存在则跳过 create。带 Check（kubectl get ns）做前置探测。",
		Category:    "deployment",
		Parameters: []SkillParameter{
			{Name: "name", Type: "string", Description: "namespace 名称", Required: true},
		},
		Executor: SkillExecutor{
			Type:    "kubectl",
			Command: `kubectl create namespace {{.name}}`,
			Timeout: 30,
		},
		Idempotent: true,
		Check: &SkillCheck{
			// 退出码 0 表示 namespace 已存在；非 0 表示需要创建
			Command: `kubectl get namespace {{.name}} -o name >/dev/null 2>&1`,
			Timeout: 15,
		},
		Tags:      []string{"k8s", "namespace", "idempotent", "bootstrap"},
		IsBuiltin: true,
	},

	{
		Name:        "kubectl_logs",
		Description: "拉取 Pod 容器日志，可指定 namespace / Pod / container 和最近行数；只读",
		Category:    "deployment",
		Parameters: []SkillParameter{
			{Name: "namespace", Type: "string", Description: "Pod 所在 namespace", Required: true},
			{Name: "pod", Type: "string", Description: "Pod 名（可加 -<hash> 后缀）", Required: true},
			{Name: "container", Type: "string", Description: "可选 container 名", Required: false, Default: ""},
			{Name: "tail", Type: "integer", Description: "最近行数", Required: false, Default: float64(200)},
			{Name: "previous", Type: "boolean", Description: "是否查看上一次崩溃前的日志", Required: false, Default: false},
		},
		Executor: SkillExecutor{
			Type: "kubectl",
			Command: `kubectl -n {{.namespace}} logs {{.pod}}` +
				`{{if ne .container "''"}} -c {{.container}}{{end}}` +
				` --tail={{.tail}}` +
				`{{if .previous}} --previous{{end}}`,
			Timeout: 60,
		},
		Tags:      []string{"k8s", "logs", "debugging", "readonly"},
		IsBuiltin: true,
	},

	// ============= 部署 / K8s 运维 skill（P1-1 续）=============
	// 下面 5 个补齐 P1-1：image 滚动更新、扩缩容、canary、blue/green、DB 迁移。

	{
		Name:        "kubectl_set_image",
		Description: "把 Deployment / StatefulSet / DaemonSet 的某个容器换成指定镜像，触发滚动更新。这是最常见的『发布新版本』动作。写操作，always 审批。",
		Category:    "deployment",
		Parameters: []SkillParameter{
			{Name: "namespace", Type: "string", Description: "目标 namespace", Required: true},
			{Name: "kind", Type: "string", Description: "资源类型", Required: false, Default: "deployment", Enum: []string{"deployment", "statefulset", "daemonset"}},
			{Name: "name", Type: "string", Description: "工作负载名称", Required: true},
			{Name: "container", Type: "string", Description: "容器名（一个 Pod 多容器时必填；单容器可填同 name）", Required: true},
			{Name: "image", Type: "string", Description: "完整镜像引用（registry/repo:tag 或带 digest）", Required: true},
		},
		Executor: SkillExecutor{
			Type:    ExecutorKubectl,
			Command: `kubectl -n {{.namespace}} set image {{.kind}}/{{.name}} {{.container}}={{.image}} --record=false`,
			Timeout: 60,
		},
		ApprovalPolicy: ApprovalPolicyAlways,
		Idempotent:     true, // 已是该 image 时 kubectl 自身 no-op
		Tags:           []string{"k8s", "deployment", "rolling_update", "image"},
		IsBuiltin:      true,
	},

	{
		Name:        "kubectl_scale",
		Description: "调整 Deployment / StatefulSet / ReplicaSet 副本数。可用于扩容应对流量、缩容节省资源、紧急 0 副本止损。写操作，risk_based 审批；缩到 0 自动升级到 medium 风险。",
		Category:    "deployment",
		Parameters: []SkillParameter{
			{Name: "namespace", Type: "string", Description: "目标 namespace", Required: true},
			{Name: "kind", Type: "string", Description: "资源类型", Required: false, Default: "deployment", Enum: []string{"deployment", "statefulset", "replicaset"}},
			{Name: "name", Type: "string", Description: "工作负载名称", Required: true},
			{Name: "replicas", Type: "integer", Description: "目标副本数（>=0）", Required: true},
		},
		Executor: SkillExecutor{
			Type:    ExecutorKubectl,
			Command: `kubectl -n {{.namespace}} scale {{.kind}}/{{.name}} --replicas={{.replicas}}`,
			Timeout: 30,
		},
		ApprovalPolicy: ApprovalPolicyRiskBased,
		RiskOverride:   "medium", // 任何 scale 都可能影响容量
		Idempotent:     true,
		Tags:           []string{"k8s", "deployment", "scale"},
		IsBuiltin:      true,
	},

	{
		Name:        "canary_create",
		Description: "基于现有 Deployment 创建一个 -canary 副本，使用新镜像并以小副本量启动；保持原服务不动，让小比例流量先验证。流量切流由 Service selector / Istio VirtualService 自行控制（本 skill 不动）。idempotent：已存在 -canary 时跳过。写操作，always 审批。",
		Category:    "deployment",
		Parameters: []SkillParameter{
			{Name: "namespace", Type: "string", Description: "目标 namespace", Required: true},
			{Name: "name", Type: "string", Description: "原 Deployment 名（不带 -canary）", Required: true},
			{Name: "container", Type: "string", Description: "要换的容器名", Required: true},
			{Name: "image", Type: "string", Description: "canary 镜像", Required: true},
			{Name: "replicas", Type: "integer", Description: "canary 副本数（建议 1~3）", Required: false, Default: float64(1)},
		},
		Executor: SkillExecutor{
			Type: ExecutorKubectl,
			// 思路：导出原 deployment 的 spec → 改 metadata.name 加 -canary、改 image、改 replicas → apply
			// 不修改 selector，让 Service 仍能基于原 label 选中（含 canary 实例）实现自然分流。
			// 用户若需"完全隔离 canary 流量"，应自行加 label canary=true 并配 Istio。
			Command: `kubectl -n {{.namespace}} get deployment {{.name}} -o json \
  | jq --arg name "{{.name}}-canary" --arg ctr "{{.container}}" --arg img "{{.image}}" --argjson rep {{.replicas}} \
       '.metadata.name=$name | .spec.replicas=$rep | (.spec.template.spec.containers[] | select(.name==$ctr) | .image)=$img | del(.metadata.uid,.metadata.resourceVersion,.metadata.creationTimestamp,.metadata.generation,.status)' \
  | kubectl -n {{.namespace}} apply -f -`,
			Timeout: 60,
		},
		ApprovalPolicy: ApprovalPolicyAlways,
		Idempotent:     true,
		Check: &SkillCheck{
			// 已存在 -canary 时短路，避免重复 apply 覆盖人工调整
			Command: `kubectl -n {{.namespace}} get deployment {{.name}}-canary -o name >/dev/null 2>&1`,
			Timeout: 15,
		},
		Tags:      []string{"k8s", "deployment", "canary", "release"},
		IsBuiltin: true,
	},

	{
		Name:        "blue_green_swap",
		Description: "蓝绿部署切流：把指定 Service 的 selector 中的 'version' 标签从 blue 切到 green（或反向）。前置假设：你已经分别有 deployment-blue / deployment-green 两套带 version=blue/green 标签的 Pod，并就绪。这一步只动 Service。写操作，always 审批；idempotent。",
		Category:    "deployment",
		Parameters: []SkillParameter{
			{Name: "namespace", Type: "string", Description: "Service 所在 namespace", Required: true},
			{Name: "service", Type: "string", Description: "Service 名", Required: true},
			{Name: "target", Type: "string", Description: "切到哪一边", Required: true, Enum: []string{"blue", "green"}},
		},
		Executor: SkillExecutor{
			Type:    ExecutorKubectl,
			Command: `kubectl -n {{.namespace}} patch service {{.service}} -p '{"spec":{"selector":{"version":"{{.target}}"}}}'`,
			Timeout: 30,
		},
		ApprovalPolicy: ApprovalPolicyAlways,
		Idempotent:     true,
		Tags:           []string{"k8s", "service", "blue_green", "release", "traffic"},
		IsBuiltin:      true,
	},

	{
		Name:        "db_migrate",
		Description: "通用数据库迁移包装：在指定 work_dir 执行 migrate / flyway / rails / alembic / 自定义命令。DATABASE_URL 通过 secret://env 注入，不落 yaml。always 审批；回滚走单独的 db_migrate_down skill。**强烈建议先 dry_run=true 看渲染结果，并提前手动备份数据库。**",
		Category:    "deployment",
		Parameters: []SkillParameter{
			{Name: "tool", Type: "string", Description: "迁移工具", Required: true, Enum: []string{"migrate", "flyway", "rails", "alembic", "custom"}},
			{Name: "command", Type: "string", Description: "tool=custom 时的完整迁移命令；其他 tool 留空走默认子命令", Required: false, Default: ""},
			{Name: "work_dir", Type: "string", Description: "执行迁移的工作目录（应包含 migrations/ 或对应工具的配置）", Required: true},
		},
		Executor: SkillExecutor{
			Type: ExecutorShell,
			// DATABASE_URL 由 Env 注入；shell 里直接用 $DATABASE_URL，不再做参数化间接引用（间接引用模板太脆弱）。
			Command: `set -e
cd "{{.work_dir}}"
case "{{.tool}}" in
  migrate)  migrate -database "$DATABASE_URL" -path ./migrations up ;;
  flyway)   flyway -url="$DATABASE_URL" migrate ;;
  rails)    bundle exec rails db:migrate ;;
  alembic)  alembic upgrade head ;;
  custom)   {{.command}} ;;
  *)        echo "unsupported tool {{.tool}}" >&2; exit 2 ;;
esac`,
			Timeout: 600,
			Env: []SkillEnv{
				// 默认从进程 env 读；想走本地 keyring 改成 secret://local/database_url
				{Name: "DATABASE_URL", Value: "secret://env/DATABASE_URL"},
			},
		},
		ApprovalPolicy: ApprovalPolicyAlways,
		Tags:           []string{"db", "migration", "deployment"},
		IsBuiltin:      true,
	},

	// ========== 通知/集成类 skills（CLI/Webhook/OpenAPI） ==========
	//
	// 这些 skill 是为"部署后通知"链路准备的：
	//   - lark_webhook_notify    →  零依赖，最易接入：填一个群机器人 webhook URL 即可
	//   - lark_bitable_append    →  写入飞书多维表格一行（需 app_id/app_secret 走 OpenAPI）
	//   - tccli_describe_instances → 调用本机已安装的 tccli 列腾讯云 ECS 实例
	//   - aliyun_ecs_describe    → 调用本机已安装的 aliyun CLI 列阿里云 ECS
	//
	// 三层接入方式详见 docs/CLI_INTEGRATION.md。
	// 所有外部凭据都通过 secret:// URI 注入到 env，不在 skill yaml 留明文。

	{
		Name:        "lark_webhook_notify",
		Description: "向飞书群机器人 webhook 发送一条文字消息。最简集成方式：只需在 secret 里存 webhook URL。常用于部署完成通知、告警上报。",
		Category:    "notification",
		Parameters: []SkillParameter{
			{Name: "title", Type: "string", Description: "消息标题（可空）", Required: false, Default: ""},
			{Name: "text", Type: "string", Description: "消息正文文本", Required: true},
		},
		Executor: SkillExecutor{
			Type: ExecutorShell,
			// 把 title/text 注入 env 而非命令行，避开 shell 转义与单引号陷阱。
			// jq -n 安全构造 JSON。
			Command: `LARK_TITLE="{{.title}}" LARK_TEXT="{{.text}}" \
jq -nc --arg title "$LARK_TITLE" --arg text "$LARK_TEXT" \
  '{msg_type:"text", content:{text: ( (if $title != "" then $title + "\n" else "" end) + $text )}}' \
| curl -sS -X POST -H "Content-Type: application/json" -d @- "$LARK_WEBHOOK_URL"`,
			Timeout: 15,
			Env: []SkillEnv{
				{Name: "LARK_WEBHOOK_URL", Value: "secret://env/LARK_WEBHOOK_URL"},
			},
		},
		Tags:      []string{"notification", "lark", "webhook", "deploy_hook"},
		IsBuiltin: true,
	},

	{
		Name:        "lark_bitable_append",
		Description: "把一行数据追加到飞书多维表格。需要 app_id/app_secret 通过 secret:// 注入，自动换 tenant_access_token 再写入。fields 是 JSON 对象字符串。",
		Category:    "notification",
		Parameters: []SkillParameter{
			{Name: "app_token", Type: "string", Description: "多维表格 app_token（URL 中那一段）", Required: true},
			{Name: "table_id", Type: "string", Description: "表格 table_id（tbl 开头）", Required: true},
			{Name: "fields", Type: "string", Description: "字段 JSON 字符串，例如 '{\"任务\":\"deploy\",\"状态\":\"ok\"}'", Required: true},
		},
		Executor: SkillExecutor{
			Type: ExecutorShell,
			Command: `set -e
TOKEN=$(curl -sS -X POST https://open.feishu.cn/open-apis/auth/v3/tenant_access_token/internal \
  -H "Content-Type: application/json" \
  -d "{\"app_id\":\"$LARK_APP_ID\",\"app_secret\":\"$LARK_APP_SECRET\"}" \
  | jq -r '.tenant_access_token')
[ -n "$TOKEN" ] && [ "$TOKEN" != "null" ] || { echo "拿不到 tenant_access_token" >&2; exit 1; }
curl -sS -X POST "https://open.feishu.cn/open-apis/bitable/v1/apps/{{.app_token}}/tables/{{.table_id}}/records" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d "$(jq -nc --argjson fields '{{.fields}}' '{fields:$fields}')"`,
			Timeout: 30,
			Env: []SkillEnv{
				{Name: "LARK_APP_ID", Value: "secret://env/LARK_APP_ID"},
				{Name: "LARK_APP_SECRET", Value: "secret://env/LARK_APP_SECRET"},
			},
		},
		Tags:      []string{"notification", "lark", "bitable", "openapi"},
		IsBuiltin: true,
	},

	{
		Name:        "lark_doc_create",
		Description: "创建一份飞书云文档（doc）并写入指定 markdown 文本。需要 app_id/app_secret。返回文档 token 与可访问 URL。",
		Category:    "notification",
		Parameters: []SkillParameter{
			{Name: "title", Type: "string", Description: "文档标题", Required: true},
			{Name: "content", Type: "string", Description: "正文 markdown 文本", Required: true},
		},
		Executor: SkillExecutor{
			Type: ExecutorShell,
			Command: `set -e
TOKEN=$(curl -sS -X POST https://open.feishu.cn/open-apis/auth/v3/tenant_access_token/internal \
  -H "Content-Type: application/json" \
  -d "{\"app_id\":\"$LARK_APP_ID\",\"app_secret\":\"$LARK_APP_SECRET\"}" \
  | jq -r '.tenant_access_token')
RESP=$(curl -sS -X POST https://open.feishu.cn/open-apis/docx/v1/documents \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d "$(jq -nc --arg title "{{.title}}" '{title:$title}')")
DOC_ID=$(echo "$RESP" | jq -r '.data.document.document_id')
[ -n "$DOC_ID" ] && [ "$DOC_ID" != "null" ] || { echo "$RESP" >&2; exit 1; }
echo "{\"document_id\":\"$DOC_ID\",\"url\":\"https://feishu.cn/docx/$DOC_ID\",\"title\":\"{{.title}}\"}"`,
			Timeout: 30,
			Env: []SkillEnv{
				{Name: "LARK_APP_ID", Value: "secret://env/LARK_APP_ID"},
				{Name: "LARK_APP_SECRET", Value: "secret://env/LARK_APP_SECRET"},
			},
		},
		Outputs: []SkillOutput{
			{Name: "document_id", From: "stdout", Source: "json", Pattern: "document_id"},
			{Name: "url", From: "stdout", Source: "json", Pattern: "url"},
		},
		Tags:      []string{"notification", "lark", "doc", "openapi"},
		IsBuiltin: true,
	},

	{
		Name:        "tccli_run",
		Description: "调用本机已安装的腾讯云 CLI (`tccli`) 执行一条只读命令。要求 ~/.tccli/default.credential 已配置或环境变量 TENCENTCLOUD_SECRET_ID/SECRET_KEY 已注入。",
		Category:    "cli",
		Parameters: []SkillParameter{
			{Name: "service", Type: "string", Description: "腾讯云服务名（如 cvm/cls/clb）", Required: true},
			{Name: "action", Type: "string", Description: "API Action（如 DescribeInstances）", Required: true},
			{Name: "params", Type: "string", Description: "可选额外参数串（如 '--Limit 5 --Filters.0.Name zone'）", Required: false, Default: ""},
			{Name: "region", Type: "string", Description: "区域，留空走默认", Required: false, Default: ""},
		},
		Executor: SkillExecutor{
			Type:    ExecutorShell,
			Command: `tccli {{.service}} {{.action}}{{if ne .region "''"}} --region {{.region}}{{end}} {{.params}}`,
			Timeout: 60,
			Env: []SkillEnv{
				{Name: "TENCENTCLOUD_SECRET_ID", Value: "secret://env/TENCENTCLOUD_SECRET_ID"},
				{Name: "TENCENTCLOUD_SECRET_KEY", Value: "secret://env/TENCENTCLOUD_SECRET_KEY"},
			},
		},
		Tags:      []string{"cli", "tencent", "tccli", "cloud"},
		IsBuiltin: true,
	},

	{
		Name:        "aliyun_cli_run",
		Description: "调用本机已安装的阿里云 CLI (`aliyun`) 执行一条命令。要求 `aliyun configure` 已完成或 ALIBABA_CLOUD_ACCESS_KEY_ID/SECRET 已注入。",
		Category:    "cli",
		Parameters: []SkillParameter{
			{Name: "product", Type: "string", Description: "产品代码（如 ecs/ros/oss）", Required: true},
			{Name: "action", Type: "string", Description: "API Action（如 DescribeInstances）", Required: true},
			{Name: "params", Type: "string", Description: "可选额外参数串（如 '--RegionId cn-hangzhou'）", Required: false, Default: ""},
		},
		Executor: SkillExecutor{
			Type:    ExecutorShell,
			Command: `aliyun {{.product}} {{.action}} {{.params}}`,
			Timeout: 60,
			Env: []SkillEnv{
				{Name: "ALIBABA_CLOUD_ACCESS_KEY_ID", Value: "secret://env/ALIBABA_CLOUD_ACCESS_KEY_ID"},
				{Name: "ALIBABA_CLOUD_ACCESS_KEY_SECRET", Value: "secret://env/ALIBABA_CLOUD_ACCESS_KEY_SECRET"},
			},
		},
		Tags:      []string{"cli", "aliyun", "cloud"},
		IsBuiltin: true,
	},
}

// RegisterBuiltinSkills 将内置技能注册到 Tools 实例
func RegisterBuiltinSkills(t *Tools) {
	for _, skillConfig := range BuiltinSkills {
		// 检查是否已注册（避免重复）
		if existing := t.Lookup(skillConfig.Name); existing != nil {
			klog.V(2).Infof("[BuiltinSkills] 技能 %s 已注册，跳过", skillConfig.Name)
			continue
		}
		skillTool, err := NewSkillTool(skillConfig)
		if err != nil {
			klog.Warningf("[BuiltinSkills] 创建内置技能失败 %s: %v", skillConfig.Name, err)
			continue
		}
		t.RegisterTool(skillTool)
		klog.V(2).Infof("[BuiltinSkills] 已注册内置技能: %s", skillConfig.Name)
	}
}
