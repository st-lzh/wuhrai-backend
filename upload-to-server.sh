#!/bin/bash

# Kubelet-Wuhrai 自动打包上传脚本
# 用途：打包所有系统版本并上传到远程服务器

set -e

# 配置
REMOTE_HOST="${REMOTE_HOST:-106.12.150.207}"
REMOTE_USER="${REMOTE_USER:-root}"
REMOTE_PATH="${REMOTE_PATH:-/etc/nginx/download/v2.0.0}"
VERSION="v2.0.0"

# 颜色输出
GREEN='\033[0;32m'
BLUE='\033[0;34m'
YELLOW='\033[1;33m'
NC='\033[0m' # No Color

log() {
    echo -e "${BLUE}[$(date +'%H:%M:%S')]${NC} $1"
}

success() {
    echo -e "${GREEN}✅ $1${NC}"
}

warning() {
    echo -e "${YELLOW}⚠️  $1${NC}"
}

# 检查是否在backend目录
if [ ! -f "cmd/main.go" ]; then
    echo "❌ 错误：请在backend目录下运行此脚本"
    exit 1
fi

log "开始打包和上传流程..."

# 1. 清理旧的build目录
log "清理旧的build目录..."
rm -rf build/ubuntu build/centos build/debian build/rocky
mkdir -p build/{ubuntu,centos,debian,rocky}
success "build目录已清理"

# 2. 打包所有版本
log "开始打包所有系统版本..."

SYSTEMS=("ubuntu" "centos" "debian" "rocky")
for system in "${SYSTEMS[@]}"; do
    log "打包 ${system} 版本..."
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o "build/${system}/kubelet-wuhrai" ./cmd

    # 计算MD5
    if [[ "$OSTYPE" == "darwin"* ]]; then
        MD5=$(md5 -q "build/${system}/kubelet-wuhrai")
    else
        MD5=$(md5sum "build/${system}/kubelet-wuhrai" | awk '{print $1}')
    fi

    SIZE=$(du -h "build/${system}/kubelet-wuhrai" | awk '{print $1}')
    success "${system}: ${SIZE}, MD5: ${MD5}"
done

success "所有版本打包完成"

# 3. 测试SSH连接
log "测试SSH连接到 ${REMOTE_USER}@${REMOTE_HOST}..."
if ! ssh -o ConnectTimeout=5 ${REMOTE_USER}@${REMOTE_HOST} "echo '连接成功'" > /dev/null 2>&1; then
    echo "❌ 无法连接到远程服务器，请检查SSH配置"
    exit 1
fi
success "SSH连接正常"

# 4. 检查远程目录
log "检查远程目录..."
ssh ${REMOTE_USER}@${REMOTE_HOST} "mkdir -p ${REMOTE_PATH}/{ubuntu,centos,debian,rocky}"
success "远程目录已准备好"

# 5. 备份旧版本（可选）
log "备份远程旧版本..."
BACKUP_DIR="${REMOTE_PATH}_backup_$(date +%Y%m%d_%H%M%S)"
ssh ${REMOTE_USER}@${REMOTE_HOST} "
    if [ -d ${REMOTE_PATH} ]; then
        cp -r ${REMOTE_PATH} ${BACKUP_DIR}
        echo '已备份到: ${BACKUP_DIR}'
    fi
" || warning "备份失败或目录不存在，继续..."

# 6. 上传所有版本
log "开始上传文件到远程服务器..."

for system in "${SYSTEMS[@]}"; do
    log "上传 ${system} 版本..."
    scp -o StrictHostKeyChecking=no "build/${system}/kubelet-wuhrai" \
        ${REMOTE_USER}@${REMOTE_HOST}:${REMOTE_PATH}/${system}/kubelet-wuhrai

    # 设置执行权限
    ssh ${REMOTE_USER}@${REMOTE_HOST} "chmod +x ${REMOTE_PATH}/${system}/kubelet-wuhrai"

    success "${system} 上传完成"
done

# 7. 验证上传
log "验证远程文件..."
echo ""
echo "========== 远程文件列表 =========="
ssh ${REMOTE_USER}@${REMOTE_HOST} "
    for system in ubuntu centos debian rocky; do
        echo \"=== \${system} ===\"
        ls -lh ${REMOTE_PATH}/\${system}/kubelet-wuhrai 2>/dev/null || echo '文件不存在'
        md5sum ${REMOTE_PATH}/\${system}/kubelet-wuhrai 2>/dev/null | awk '{print \"MD5: \" \$1}'
        echo \"\"
    done
"
echo "=================================="

# 8. 上传安装脚本（如果存在）
if [ -f "../install-kubelet-wuhrai.sh" ]; then
    log "上传安装脚本..."
    scp ../install-kubelet-wuhrai.sh ${REMOTE_USER}@${REMOTE_HOST}:${REMOTE_PATH}/install-kubelet-wuhrai.sh
    ssh ${REMOTE_USER}@${REMOTE_HOST} "chmod +x ${REMOTE_PATH}/install-kubelet-wuhrai.sh"
    success "安装脚本已上传"
fi

echo ""
success "========== 全部完成 =========="
echo ""
echo "📦 打包版本: ${VERSION}"
echo "🌐 远程地址: ${REMOTE_USER}@${REMOTE_HOST}:${REMOTE_PATH}"
echo "📥 下载地址:"
for system in "${SYSTEMS[@]}"; do
    echo "   ${system}: http://${REMOTE_HOST}/download/${VERSION}/${system}/kubelet-wuhrai"
done
echo ""
log "提示: 备份位于 ${BACKUP_DIR}"
