# backend/docs — 后端开发者文档索引

> 本目录是 **后端工程师向**的实现细节：构建、CentOS 部署、流式输出原理、模型 provider 接入。
> **用户向 / 运维向 / 架构向**的文档已迁移到仓库根的 [`/docs`](../../docs)，下方有索引。
> 历史归档（如旧版 API 报告）保留以备追溯，**新写文档请放在 `/docs`，不要放这里**。

---

## 1. 仓库根 `/docs/`（用户向 + 运维向 + 架构向，**当前最新**）

按运维链路顺序排列，新工程师按此顺序读完即可上手：

| 文档 | 适合谁看 | 一句话 |
|---|---|---|
| [`/docs/USAGE.md`](../../docs/USAGE.md)                       | 全员 | CLI / HTTP / MCP 三种入口的快速上手 |
| [`/docs/CHAT_USAGE.md`](../../docs/CHAT_USAGE.md)             | 飞书/微信用户 | 在聊天群 @机器人 怎么用、self-improving 自动生效不需参数、FAQ |
| [`/docs/SELF_IMPROVING_AGENT.md`](../../docs/SELF_IMPROVING_AGENT.md) | 全员 | Lesson Loop 四阶段：失败自动捕获 → 反思 → 审批 → skill 补丁建议 |
| [`/docs/FRONTEND_BACKEND_INTEGRATION.md`](../../docs/FRONTEND_BACKEND_INTEGRATION.md) | 运维/集成方 | Wuhr-AI-ops 前端 ↔ kubelet-wuhrai 后端联调：架构、部署、API、安全审计、故障排查 |
| [`/docs/FRONTEND_BACKEND_INTEGRATION_PLAN.md`](../../docs/FRONTEND_BACKEND_INTEGRATION_PLAN.md) | 架构 | 联调策略原稿（已 lock）；含 18 路由设计、菜单方案、X-Actor 鉴权决策 |
| [`/docs/PRODUCTION.md`](../../docs/PRODUCTION.md)             | 运维 | 部署拓扑、TLS、API Key/OIDC、限流、备份恢复、systemd、审计 |
| [`/docs/PRODUCTION_CHECKLIST.md`](../../docs/PRODUCTION_CHECKLIST.md) | 运维 | 上线前 9 步端到端验收清单（按路线图 §验证方案） |
| [`/docs/API.md`](../../docs/API.md)                           | 集成方 | 后端 HTTP REST + SSE 接口完整参考（前端已解耦，本文档不再含 Next.js） |
| [`/docs/REMOTE_MANAGEMENT.md`](../../docs/REMOTE_MANAGEMENT.md) | 运维 | hosts.yaml schema、jumphost、SFTP、并行 fan-out、OS facts |
| [`/docs/MEMORY.md`](../../docs/MEMORY.md)                     | 全员 | 三层记忆 + 四种类型 + 索引化 + 陈旧检测 + project/cluster 命名空间 |
| [`/docs/SKILL_AUTHORING.md`](../../docs/SKILL_AUTHORING.md)   | Skill 作者 | YAML/MD frontmatter、5 种执行器、approval、dry-run、Git 分发、内置 skill 速查表 |
| [`/docs/CLI_INTEGRATION.md`](../../docs/CLI_INTEGRATION.md)   | Skill 作者 | Webhook / OpenAPI / 本地 CLI 三层集成模型，5 个内置 skill 详解 |
| [`/docs/OBSERVABILITY.md`](../../docs/OBSERVABILITY.md)       | 运维 | Prometheus metrics + OpenTelemetry traces 接入 |
| [`/docs/HARNESS_OPTIMIZATION_PLAN.md`](../../docs/HARNESS_OPTIMIZATION_PLAN.md) | 架构 | LLM 上下文压缩、token 预算、prompt cache 策略 |
| [`/docs/WHATS_NEW.md`](../../docs/WHATS_NEW.md)               | 全员 | 每轮迭代的"新加了什么、能干什么、文件在哪"备忘 |
| [`/AGENTS.md`](../../AGENTS.md)                               | 接手者 (LLM/人) | 项目根引导：架构 / 构建 / 约定 / 反模式 / 常见任务（30 分钟看完省 1–2 小时摸索）|

---

## 2. 本目录 `backend/docs/`（保留：构建 / Provider / 历史报告）

下面这些是仍然有效的后端工程师向文档：

### 2.1 构建与部署

| 文档 | 内容 |
|---|---|
| [BUILD_GUIDE.md](./BUILD_GUIDE.md)                   | Go 模块构建、跨平台 cross-compile、CGO 注意点 |
| [BUILD_SCRIPTS_GUIDE.md](./BUILD_SCRIPTS_GUIDE.md)   | `scripts/build.sh` 等辅助脚本说明 |
| [CENTOS7_DEPLOYMENT.md](./CENTOS7_DEPLOYMENT.md)     | CentOS 7 老内核 / glibc 兼容部署 |
| [DEPLOYMENT.md](./DEPLOYMENT.md)                     | 后端独立部署拓扑（无前端）；建议读 `/docs/PRODUCTION.md` 优先 |
| [TROUBLESHOOTING.md](./TROUBLESHOOTING.md)           | 后端工程师常见调试问题 |
| [contributing.md](./contributing.md)                 | 提 PR 指引 |

### 2.2 Provider / Agent / Tool 子系统

| 文档 | 内容 |
|---|---|
| [AGENT_MODE_GUIDE.md](./AGENT_MODE_GUIDE.md)         | Agent 主循环、流式输出、ReAct 模式实现细节 |
| [CUSTOM_TOOLS_GUIDE.md](./CUSTOM_TOOLS_GUIDE.md)     | 写一个新 Tool 的代码层步骤（不是 Skill；Skill 见 `/docs/SKILL_AUTHORING.md`） |
| [TOOL_MODE_SOLUTION.md](./TOOL_MODE_SOLUTION.md)     | Function calling vs Tool-use shim 对比 |
| [OPENROUTER_GUIDE.md](./OPENROUTER_GUIDE.md)         | 通过 OpenRouter 接入 12+ 模型 |
| [VLLM_SGLANG_GUIDE.md](./VLLM_SGLANG_GUIDE.md)       | 自托管 vLLM / SGLang 接入 |

### 2.3 历史归档（仅作追溯，不再维护）

| 文档 | 替代品 |
|---|---|
| [USAGE.md](./USAGE.md)                                       | 已被 [`/docs/USAGE.md`](../../docs/USAGE.md) 取代 |
| [KUBELET_WUHRAI_API_GUIDE.md](./KUBELET_WUHRAI_API_GUIDE.md) | 已被 [`/docs/API.md`](../../docs/API.md) 取代 |
| [HTTP_API_COMPLETION_REPORT.md](./HTTP_API_COMPLETION_REPORT.md) | 历史里程碑报告，仅追溯 |
| [FINAL_TEST_REPORT.md](./FINAL_TEST_REPORT.md)               | 历史里程碑报告，仅追溯 |
| [kaifa.md](./kaifa.md) / [template.md](./template.md)        | 早期开发笔记 / 模板 |
| `http-api-migration/`                                        | Phase 1/2 迁移设计稿，归档 |

---

## 3. 新人 30 分钟上手路径

```
/docs/USAGE.md            # 知道这个项目能干啥（10 分钟）
  ↓
/docs/SKILL_AUTHORING.md  # 知道核心抽象是 Skill（10 分钟）
  ↓
/docs/PRODUCTION.md       # 知道怎么上线（10 分钟）
```

剩下的按需查：写自己的 skill → SKILL_AUTHORING + CLI_INTEGRATION；接外部 LLM → OPENROUTER_GUIDE + VLLM_SGLANG_GUIDE；上 metrics → OBSERVABILITY；上线 checklist → PRODUCTION_CHECKLIST。

---

## 4. 文档维护原则

- **新文档默认写在 `/docs`**。`backend/docs/` 仅放纯后端工程师向（构建 / provider / 历史报告）。
- **修文档优先级**：当 `backend/docs/` 与 `/docs/` 描述同一主题但内容冲突时，**以 `/docs/` 为准**。
- 改文档**不需要改版本号**；最近修改时间看 `git log`。
- 旧 README 那种"待创建"占位符已经全部清掉——上线后没填的就别立 flag 了，需要时再写。

---

## 5. 联系方式

- 提问 / Bug：[GitHub Issues](https://github.com/st-lzh/kubelet-wuhrai/issues)
- 维护者：[@st-lzh](https://github.com/st-lzh)
