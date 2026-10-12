#!/usr/bin/env bash

# 构建 Linux amd64 二进制并通过 deploy.sh 安全部署。

set -Eeuo pipefail

RED='\033[0;31m'
GREEN='\033[0;32m'
BLUE='\033[0;34m'
NC='\033[0m'

log_info() { echo -e "${BLUE}[INFO]${NC} $*"; }
log_success() { echo -e "${GREEN}[SUCCESS]${NC} $*"; }
log_error() { echo -e "${RED}[ERROR]${NC} $*" >&2; }

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
VERSION="${1:-dev}"
BUILD_DATE="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
OUTPUT_DIR="${BUILD_DIR:-${SCRIPT_DIR}/build/deploy}"
OUTPUT_BINARY="${OUTPUT_DIR}/kubelet-wuhrai"
SERVER_HOST="${SERVER_HOST:-106.12.150.207}"
SERVER_USER="${SERVER_USER:-root}"

if ! command -v go >/dev/null 2>&1; then
  log_error "未找到 Go，无法构建后端。"
  exit 1
fi

mkdir -p "${OUTPUT_DIR}"

log_info "运行后端测试"
(
  cd "${SCRIPT_DIR}"
  go test ./pkg/...
)

log_info "构建 Linux amd64 二进制: ${OUTPUT_BINARY}"
(
  cd "${SCRIPT_DIR}"
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build \
    -trimpath \
    -ldflags "-X main.version=${VERSION} -X main.date=${BUILD_DATE}" \
    -o "${OUTPUT_BINARY}" ./cmd
)
chmod +x "${OUTPUT_BINARY}"

log_info "部署到 ${SERVER_USER}@${SERVER_HOST}，对外端口 2081"
"${SCRIPT_DIR}/deploy.sh" "${OUTPUT_BINARY}"

log_success "构建与部署完成"
