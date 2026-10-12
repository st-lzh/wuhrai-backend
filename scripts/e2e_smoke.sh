#!/usr/bin/env bash
# Copyright 2024 kubelet-wuhrai Contributors
# Licensed under the kubelet-wuhrai Custom License.
#
# E2E smoke test for kubelet-wuhrai (含 self-improving 全套 + 管理面)
#
# 用途：
#   - 上线前一键跑过 PRODUCTION_CHECKLIST 里"绝大多数自动可验"的关键步骤
#   - CI 里加 cron 周期跑做回归监测
#   - 不替代完整 checklist（涉及人工 / Lark / 浏览器的步骤不在范围）
#
# 用法：
#   API_KEY=<admin secret> ./scripts/e2e_smoke.sh
#   API_KEY=xxx BASE_URL=http://prod-host:8888 ./scripts/e2e_smoke.sh
#
# 依赖：curl + jq（macOS: brew install jq）
#
# 退出码：0 全过；非 0 表示至少 1 步失败（具体看输出）

set -uo pipefail

# ---------- 配置（环境变量覆盖）----------

BASE_URL="${BASE_URL:-http://localhost:8888}"
API_KEY="${API_KEY:?需要环境变量 API_KEY=<backend api_keys.yaml 里 admin role 那条的 secret>}"
ACTOR="${ACTOR:-e2e-smoke}"

# 临时 outcome 用的目录（如果 backend 启动时配了 --improve-dir，建议这里指向同一个）
TMP_OUTCOMES="${TMP_OUTCOMES:-/tmp/e2e-smoke-outcomes}"

# ---------- 输出辅助 ----------

RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[0;33m'
RESET='\033[0m'

PASS_COUNT=0
FAIL_COUNT=0
SKIP_COUNT=0
FAILED_STEPS=()

pass() { printf "${GREEN}  ✓${RESET} %s\n" "$*"; PASS_COUNT=$((PASS_COUNT+1)); }
fail() { printf "${RED}  ✗${RESET} %s\n" "$*"; FAIL_COUNT=$((FAIL_COUNT+1)); FAILED_STEPS+=("$*"); }
skip() { printf "${YELLOW}  ⊘${RESET} %s（跳过）\n" "$*"; SKIP_COUNT=$((SKIP_COUNT+1)); }
step() { printf "\n${YELLOW}▶${RESET} %s\n" "$*"; }

# Curl helper：自动带 api key + actor，超时 30s
curl_admin() {
  curl -sS --max-time 30 \
    -H "X-API-Key: $API_KEY" \
    -H "X-Actor: $ACTOR" \
    "$@"
}

# 检查命令存在
require_cmd() {
  command -v "$1" >/dev/null 2>&1 || { fail "缺少命令 $1，请先安装"; exit 2; }
}

# ---------- 前置 ----------

require_cmd curl
require_cmd jq

echo "============================================="
echo " kubelet-wuhrai e2e smoke test"
echo "============================================="
echo " BASE_URL: $BASE_URL"
echo " ACTOR   : $ACTOR"
echo " API_KEY : $(echo "$API_KEY" | head -c 8)..."
echo "============================================="

# ---------- 步骤 1: 健康检查 ----------

step "1. /api/health 不带鉴权可访问"
if curl -sS --max-time 5 "$BASE_URL/api/health" | jq -e '.success or .status' >/dev/null 2>&1; then
  pass "/api/health 返回 success"
else
  fail "/api/health 不可达或返回异常"
  echo "提示：backend 没启动？或端口不对？base_url=$BASE_URL"
  exit 2
fi

# ---------- 步骤 2: 鉴权矩阵 ----------

step "2. 鉴权：错的 key → 401"
CODE=$(curl -sS -o /dev/null -w "%{http_code}" \
  -H "X-API-Key: WRONG-KEY-XYZ" "$BASE_URL/api/v1/improve/lessons")
if [ "$CODE" = "401" ]; then
  pass "错 key 返回 401"
else
  fail "错 key 应返 401 实际 $CODE（鉴权可能没启用）"
fi

step "3. 鉴权：对的 key → 200"
if curl_admin "$BASE_URL/api/v1/improve/lessons" | jq -e '.success' >/dev/null 2>&1; then
  pass "对的 key 列 lessons 返回 200"
else
  fail "对的 key 调 lessons 失败（improve_enabled 没开？）"
  echo "提示：backend 启动需带 --improve-enabled"
  exit 2
fi

# ---------- 步骤 4: 写操作要 admin role（X-Actor 可缺；缺时归 API key subject）----------

step "4. 写操作：非 admin API key → 403"
# 注意：admin key + 无 X-Actor 是合法的（actor 归 API key subject），不报错。
# 真正的鉴权检查是 admin role；用一个虚构的非 admin key 应该被先级 401（key 不存在）拦下来。
# 这里改成验证非 admin 路径返回 401（因为虚假 key）；准确的 admin role test 在单测覆盖。
CODE=$(curl -sS -o /dev/null -w "%{http_code}" \
  -X POST -H "X-API-Key: FAKE-NON-ADMIN-KEY" \
  -H "X-Actor: smoke-test-user" \
  "$BASE_URL/api/v1/improve/lessons" -d '{"text":"x"}')
if [ "$CODE" = "401" ]; then
  pass "虚假 key 写 lessons 返 401"
else
  fail "虚假 key 应返 401 实际 $CODE"
fi

# ---------- 步骤 5: Lessons CRUD round-trip ----------

step "5. Lessons CRUD round-trip"
CREATE_RESP=$(curl_admin -X POST "$BASE_URL/api/v1/improve/lessons" \
  -d '{"skill_pattern":"smoke_test_skill","text":"e2e smoke test lesson","severity":"info"}')
LESSON_ID=$(echo "$CREATE_RESP" | jq -r '.data.id // empty')
if [ -n "$LESSON_ID" ]; then
  pass "POST 新建 lesson 返回 id=$LESSON_ID"
else
  fail "POST 新建 lesson 失败：$CREATE_RESP"
  LESSON_ID=""
fi

if [ -n "$LESSON_ID" ]; then
  GOT=$(curl_admin "$BASE_URL/api/v1/improve/lessons/$LESSON_ID" | jq -r '.data.text // empty')
  if [ "$GOT" = "e2e smoke test lesson" ]; then
    pass "GET 单条 lesson 拿回内容一致"
  else
    fail "GET 单条 lesson 内容不一致：'$GOT'"
  fi

  DEL_CODE=$(curl_admin -X DELETE -o /dev/null -w "%{http_code}" \
    "$BASE_URL/api/v1/improve/lessons/$LESSON_ID")
  if [ "$DEL_CODE" = "200" ]; then
    pass "DELETE 删除 lesson 返回 200"
  else
    fail "DELETE 应返 200 实际 $DEL_CODE"
  fi
fi

# ---------- 步骤 6: Effectiveness 接口可用（结果可能 inconclusive，那不是 bug）----------

step "6. Effectiveness 接口"
# 再建一个 lesson 用于度量
TMP_ID=$(curl_admin -X POST "$BASE_URL/api/v1/improve/lessons" \
  -d '{"skill_pattern":"smoke_test_eff","text":"effectiveness test","severity":"warn"}' | jq -r '.data.id')
if [ -n "$TMP_ID" ] && [ "$TMP_ID" != "null" ]; then
  VERDICT=$(curl_admin "$BASE_URL/api/v1/improve/lessons/$TMP_ID/effectiveness?baseline_days=7" \
    | jq -r '.data.verdict // empty')
  if [ -n "$VERDICT" ]; then
    pass "Effectiveness 返回 verdict=$VERDICT"
  else
    fail "Effectiveness 接口失败"
  fi
  # 清理
  curl_admin -X DELETE "$BASE_URL/api/v1/improve/lessons/$TMP_ID" >/dev/null
else
  skip "Effectiveness（无法建测试 lesson）"
fi

# ---------- 步骤 7: 批量 effectiveness ----------

step "7. Lessons effectiveness 批量"
COUNT=$(curl_admin "$BASE_URL/api/v1/improve/lessons/effectiveness" | jq -r '.data.count // empty')
if [ -n "$COUNT" ]; then
  pass "批量 effectiveness 返回 count=$COUNT"
else
  fail "批量 effectiveness 失败"
fi

# ---------- 步骤 8: Outcomes 列表 + stats ----------

step "8. Outcomes API"
if curl_admin "$BASE_URL/api/v1/improve/outcomes?since_seconds=86400" | jq -e '.success' >/dev/null; then
  pass "outcomes 列表返回 success"
else
  fail "outcomes 列表失败"
fi
if curl_admin "$BASE_URL/api/v1/improve/outcomes/stats" | jq -e '.data.total != null' >/dev/null; then
  pass "outcomes/stats 返回 total"
else
  fail "outcomes/stats 失败"
fi

# ---------- 步骤 9: Outcomes 导出 CSV（验证 UTF-8 BOM）----------

step "9. Outcomes 导出 CSV"
CSV_FIRST_BYTES=$(curl_admin -o - -D /dev/null \
  "$BASE_URL/api/v1/improve/outcomes/export?format=csv&since_seconds=3600&limit=1" | head -c 3 | xxd -p)
if [ "$CSV_FIRST_BYTES" = "efbbbf" ]; then
  pass "CSV 含 UTF-8 BOM（efbbbf）"
else
  fail "CSV 前 3 字节不是 BOM：$CSV_FIRST_BYTES（Excel 中文可能乱码）"
fi

# ---------- 步骤 10: auto-reflect status ----------

step "10. auto-reflect 状态"
AR_RESP=$(curl_admin "$BASE_URL/api/v1/improve/reflect/status")
# 接口返回 success=true 是关键；enabled 可 true 可 false（按启动 flag 决定）
if echo "$AR_RESP" | jq -e '.success == true' >/dev/null 2>&1; then
  AR_ENABLED=$(echo "$AR_RESP" | jq -r '.data.enabled // false')
  if [ "$AR_ENABLED" = "true" ]; then
    RUNS=$(echo "$AR_RESP" | jq -r '.data.total_runs // 0')
    pass "auto-reflect 已启用，已运行 $RUNS 次"
  else
    skip "auto-reflect 未启用（启动加 --improve-auto-reflect-interval 24h 即开）"
  fi
else
  fail "auto-reflect 状态接口异常：$AR_RESP"
fi

# ---------- 步骤 11: Skills 列表 + 内置 + dry-run ----------

step "11. Skills API"
SK_COUNT=$(curl_admin "$BASE_URL/api/v1/improve/skills" | jq -r '.data.count // empty')
if [ -n "$SK_COUNT" ] && [ "$SK_COUNT" -gt 0 ]; then
  pass "skills 列表 count=$SK_COUNT"
else
  fail "skills 列表为空或失败"
fi

# kubectl_set_image 是 builtin
if curl_admin "$BASE_URL/api/v1/improve/skills/kubectl_set_image" | jq -e '.data.is_builtin == true' >/dev/null; then
  pass "kubectl_set_image 详情含 is_builtin=true"
else
  fail "kubectl_set_image 详情异常（builtin skill 应该存在）"
fi

# dry-run
DR_RESP=$(curl_admin -X POST \
  "$BASE_URL/api/v1/improve/skills/kubectl_set_image/dry-run" \
  -d '{"args":{"namespace":"test","kind":"deployment","name":"x","container":"app","image":"img:v1"}}')
DR_FLAG=$(echo "$DR_RESP" | jq -r '.data.result.dry_run // empty')
if [ "$DR_FLAG" = "true" ]; then
  pass "kubectl_set_image dry-run 返回 dry_run=true（未真执行）"
else
  fail "dry-run 失败 / 未标 dry_run：$DR_RESP"
fi

# Builtin 不能编辑
EDIT_CODE=$(curl_admin -X PUT -o /dev/null -w "%{http_code}" \
  "$BASE_URL/api/v1/improve/skills/kubectl_set_image/source" \
  -d '{"content":"name: kubectl_set_image\ndescription: x\nexecutor:\n  type: shell\n  command: echo\n"}')
if [ "$EDIT_CODE" = "422" ]; then
  pass "PUT builtin skill source 返回 422（拒绝改内置）"
else
  fail "PUT builtin source 应返 422 实际 $EDIT_CODE"
fi

# ---------- 步骤 12: Memory 列表 ----------

step "12. Memory API"
MEM_RESP=$(curl_admin "$BASE_URL/api/v1/improve/memory/entries")
if echo "$MEM_RESP" | jq -e '.success' >/dev/null; then
  MEM_COUNT=$(echo "$MEM_RESP" | jq -r '.data.count // 0')
  pass "memory/entries 返回 count=$MEM_COUNT"
elif echo "$MEM_RESP" | jq -e '.code == "memory_disabled"' >/dev/null; then
  skip "Memory 未启用（启动需带 --memory-dir）"
else
  fail "memory/entries 异常：$MEM_RESP"
fi

# ---------- 步骤 13: Patches list（可空）----------

step "13. Patches API"
P_RESP=$(curl_admin "$BASE_URL/api/v1/improve/patches")
P_COUNT=$(echo "$P_RESP" | jq -r '.data.count // empty')
if [ -n "$P_COUNT" ]; then
  pass "patches 列表返回 count=$P_COUNT（空也算正常）"
else
  fail "patches 接口异常：$P_RESP"
fi

# ---------- 步骤 14: Prometheus /metrics 含 improve 指标 ----------
#
# 注意：检查 HELP/TYPE 注释而不是数据行。许多 counter 只在第一次 Inc 时才产生数据行，
# 但 HELP/TYPE 注释在包 init 注册时就出现。我们要验证的是"注册成功"，不是"业务调过"。

step "14. Prometheus /metrics 注册了 improve 指标"
# /metrics 走 server 鉴权（生产应通过 reverse proxy IP allowlist 限制；这里复用 admin key）
METRICS_RAW=$(curl -sS --max-time 10 -H "X-API-Key: $API_KEY" "$BASE_URL/metrics")

# 用 HELP 注释判断是否注册（无论有没有数据行）
EXPECTED_METRICS=(
  "kubelet_wuhrai_improve_outcomes_total"
  "kubelet_wuhrai_improve_lessons_active"
  "kubelet_wuhrai_improve_proposed_active"
  "kubelet_wuhrai_improve_auto_reflect_runs_total"
  "kubelet_wuhrai_improve_auto_reflect_last_run_timestamp"
  "kubelet_wuhrai_improve_lesson_recall_searches_total"
  "kubelet_wuhrai_improve_lesson_recall_hits_total"
  "kubelet_wuhrai_improve_lesson_recall_duration_seconds"
)
REG_COUNT=0
MISSING=()
for m in "${EXPECTED_METRICS[@]}"; do
  if echo "$METRICS_RAW" | grep -qE "^# (HELP|TYPE) $m( |$)"; then
    REG_COUNT=$((REG_COUNT+1))
  else
    MISSING+=("$m")
  fi
done

if [ "$REG_COUNT" -eq "${#EXPECTED_METRICS[@]}" ]; then
  pass "/metrics 注册了全部 ${#EXPECTED_METRICS[@]} 个 improve 指标"
else
  fail "/metrics 缺 $((${#EXPECTED_METRICS[@]} - REG_COUNT)) 个：${MISSING[*]}"
fi

# 提示：smoke 自身的 CRUD 应该至少触发 lessons_active 数据行
if echo "$METRICS_RAW" | grep -qE "^kubelet_wuhrai_improve_lessons_active "; then
  pass "lessons_active 已有数据行（gauge 被业务更新过）"
else
  skip "lessons_active 无数据行（lesson store 可能为空）"
fi

# ---------- 步骤 15: Proposed 队列（lesson approve/reject 状态机）----------

step "15. Proposed queue"
PR_RESP=$(curl_admin "$BASE_URL/api/v1/improve/proposed")
if echo "$PR_RESP" | jq -e '.success' >/dev/null; then
  PR_COUNT=$(echo "$PR_RESP" | jq -r '.data.count // 0')
  pass "proposed 队列返回 count=$PR_COUNT pending"
else
  fail "proposed 接口失败：$PR_RESP"
fi

# ---------- 汇总 ----------

echo ""
echo "============================================="
echo " 结果汇总"
echo "============================================="
printf " ${GREEN}PASS${RESET}: %d\n" "$PASS_COUNT"
printf " ${RED}FAIL${RESET}: %d\n" "$FAIL_COUNT"
printf " ${YELLOW}SKIP${RESET}: %d\n" "$SKIP_COUNT"
echo "============================================="

if [ "$FAIL_COUNT" -gt 0 ]; then
  echo ""
  echo "失败的步骤："
  for s in "${FAILED_STEPS[@]}"; do
    echo "  - $s"
  done
  echo ""
  echo "排查路径：参考 docs/PRODUCTION_CHECKLIST.md '失败时的常见排查路径'"
  exit 1
fi

echo ""
echo "✅ 所有自动可验步骤通过。"
echo "   人工验收（飞书通知 / Web 浏览器 / 真实 K8s skill 执行）请按"
echo "   docs/PRODUCTION_CHECKLIST.md 步骤 19/26/27 手动确认。"
exit 0
