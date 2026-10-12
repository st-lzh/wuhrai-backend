#!/usr/bin/env bash

# 安全部署 kubelet-wuhrai 到现有 systemd 服务。
# 该脚本只替换二进制，不创建或改写 systemd unit，避免丢失服务器参数。

set -Eeuo pipefail

RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m'

log_info() { echo -e "${BLUE}[INFO]${NC} $*"; }
log_success() { echo -e "${GREEN}[SUCCESS]${NC} $*"; }
log_warning() { echo -e "${YELLOW}[WARNING]${NC} $*"; }
log_error() { echo -e "${RED}[ERROR]${NC} $*" >&2; }

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SERVER_HOST="${SERVER_HOST:-106.12.150.207}"
SERVER_USER="${SERVER_USER:-root}"
SSH_PORT="${SSH_PORT:-22}"
SERVICE_NAME="${SERVICE_NAME:-kubelet-wuhrai}"
REMOTE_BINARY="${REMOTE_BINARY:-/usr/local/bin/kubelet-wuhrai}"
REMOTE_HEALTH_URL="${REMOTE_HEALTH_URL:-http://127.0.0.1:8888/api/health}"
PUBLIC_HEALTH_URL="${PUBLIC_HEALTH_URL:-http://${SERVER_HOST}:2081/api/health}"
LOCAL_BINARY="${1:-${SCRIPT_DIR}/build/deploy/kubelet-wuhrai}"
REMOTE_STAGE="/tmp/${SERVICE_NAME}.new.$$"
SSH_CONTROL_PATH="/tmp/wuhr-%C"

SSH_OPTS=(
  -p "${SSH_PORT}"
  -o BatchMode=yes
  -o ConnectTimeout=10
  -o ControlMaster=auto
  -o ControlPersist=120
  -o "ControlPath=${SSH_CONTROL_PATH}"
)
SCP_OPTS=(
  -P "${SSH_PORT}"
  -o BatchMode=yes
  -o ConnectTimeout=10
  -o ControlMaster=auto
  -o ControlPersist=120
  -o "ControlPath=${SSH_CONTROL_PATH}"
)
TARGET="${SERVER_USER}@${SERVER_HOST}"

cleanup_stage() {
  ssh "${SSH_OPTS[@]}" "${TARGET}" "rm -f '${REMOTE_STAGE}'" >/dev/null 2>&1 || true
  ssh "${SSH_OPTS[@]}" -O exit "${TARGET}" >/dev/null 2>&1 || true
}
trap cleanup_stage EXIT

if [[ ! -f "${LOCAL_BINARY}" ]]; then
  log_error "找不到待部署二进制: ${LOCAL_BINARY}"
  log_error "请先运行 ./quick-deploy.sh，或将 Linux amd64 二进制路径作为第一个参数传入。"
  exit 1
fi

if [[ ! -x "${LOCAL_BINARY}" ]]; then
  log_warning "二进制没有执行权限，将继续上传并在服务器端设置权限。"
fi

log_info "检查 SSH Key 连接: ${TARGET}:${SSH_PORT}"
ssh "${SSH_OPTS[@]}" "${TARGET}" true

log_info "检查现有 systemd 服务和远程二进制"
ssh "${SSH_OPTS[@]}" "${TARGET}" bash -s -- "${SERVICE_NAME}" "${REMOTE_BINARY}" <<'REMOTE_CHECK'
set -Eeuo pipefail
service_name="$1"
remote_binary="$2"

systemctl cat "${service_name}" >/dev/null
test -f "${remote_binary}"
REMOTE_CHECK

log_info "上传新二进制到临时路径"
scp "${SCP_OPTS[@]}" "${LOCAL_BINARY}" "${TARGET}:${REMOTE_STAGE}"

log_info "原子替换二进制并重启现有 systemd 服务"
ssh "${SSH_OPTS[@]}" "${TARGET}" bash -s -- \
  "${SERVICE_NAME}" "${REMOTE_BINARY}" "${REMOTE_HEALTH_URL}" "${REMOTE_STAGE}" <<'REMOTE_DEPLOY'
set -Eeuo pipefail

service_name="$1"
remote_binary="$2"
health_url="$3"
stage_file="$4"
timestamp="$(date +%Y%m%d_%H%M%S)"
binary_backup="${remote_binary}.backup-${timestamp}"
unit_fragment="$(systemctl show -p FragmentPath --value "${service_name}")"
unit_backup=""

if [[ -z "${unit_fragment}" || ! -f "${unit_fragment}" ]]; then
  echo "无法定位 ${service_name} 的 systemd unit" >&2
  exit 1
fi

if [[ ! -f "${stage_file}" ]]; then
  echo "上传文件不存在: ${stage_file}" >&2
  exit 1
fi

cp -a "${remote_binary}" "${binary_backup}"
unit_backup="${unit_fragment}.backup-${timestamp}"
cp -a "${unit_fragment}" "${unit_backup}"

install -m 0755 "${stage_file}" "${remote_binary}.new"
mv -f "${remote_binary}.new" "${remote_binary}"
rm -f "${stage_file}"

rollback() {
  echo "新版本启动失败，正在回滚到 ${binary_backup}" >&2
  cp -a "${binary_backup}" "${remote_binary}"
  systemctl restart "${service_name}" || true
}

if ! systemctl restart "${service_name}"; then
  rollback
  exit 1
fi

healthy=false
for _ in $(seq 1 30); do
  if systemctl is-active --quiet "${service_name}" && curl --fail --silent "${health_url}" >/dev/null; then
    healthy=true
    break
  fi
  sleep 1
done

if [[ "${healthy}" != "true" ]]; then
  systemctl status "${service_name}" --no-pager -l >&2 || true
  journalctl -u "${service_name}" -n 50 --no-pager >&2 || true
  rollback
  exit 1
fi

echo "服务已启动，二进制备份: ${binary_backup}"
echo "systemd unit 未修改，备份: ${unit_backup}"
REMOTE_DEPLOY

log_info "验证对外统一端口 2081"
if ! curl --fail --silent --show-error --retry 5 --retry-delay 1 "${PUBLIC_HEALTH_URL}" >/dev/null; then
  log_error "服务内部健康，但对外健康检查失败: ${PUBLIC_HEALTH_URL}"
  log_error "请检查服务器上的 Nginx 2081 反向代理配置。"
  exit 1
fi

trap - EXIT
log_success "部署完成，现有 systemd 配置已保留。"
echo "服务: ${SERVICE_NAME}"
echo "地址: http://${SERVER_HOST}:2081"
echo "健康检查: ${PUBLIC_HEALTH_URL}"
