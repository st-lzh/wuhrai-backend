#!/bin/bash

# kubelet-wuhrai 快速构建脚本
# 专门构建常用的Linux发行版和架构

set -e

# 颜色定义
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m'

# 项目信息
PROJECT_NAME="kubelet-wuhrai"
VERSION="v2.0.0"
BUILD_TIME=$(date +"%Y%m%d_%H%M%S")
QUICK_BUILD_DIR="quick-builds"

# 常用平台（Linux发行版重点支持）
PLATFORMS=(
    "linux/amd64:linux-amd64"
    "linux/arm64:linux-arm64"
    "linux/x86:linux-x86"
    "linux/arm:linux-armv7"
    "darwin/amd64:darwin-amd64"
    "darwin/arm64:darwin-arm64"
)

# 日志函数
log_info() { echo -e "${BLUE}[INFO]${NC} $1"; }
log_success() { echo -e "${GREEN}[SUCCESS]${NC} $1"; }
log_warning() { echo -e "${YELLOW}[WARNING]${NC} $1"; }
log_error() { echo -e "${RED}[ERROR]${NC} $1"; }

# 快速构建
quick_build() {
    log_info "开始快速构建常用平台..."
    
    # 清理并创建目录
    rm -rf "$QUICK_BUILD_DIR"
    mkdir -p "$QUICK_BUILD_DIR"
    
    local success_count=0
    local total_count=${#PLATFORMS[@]}

    for platform_info in "${PLATFORMS[@]}"; do
        local platform=$(echo "$platform_info" | cut -d':' -f1)
        local platform_name=$(echo "$platform_info" | cut -d':' -f2)
        local goos=$(echo "$platform" | cut -d'/' -f1)
        local goarch=$(echo "$platform" | cut -d'/' -f2)
        
        log_info "构建 $platform_name..."
        
        # 设置环境变量
        export GOOS=$goos
        export GOARCH=$goarch
        export CGO_ENABLED=0
        
        # 构建二进制文件
        local binary_name="$PROJECT_NAME"
        local temp_dir="$QUICK_BUILD_DIR/temp-${platform_name}"
        local final_dir="$QUICK_BUILD_DIR/${PROJECT_NAME}-${VERSION}"

        # 创建临时目录结构
        mkdir -p "$temp_dir"

        if go build -ldflags "-s -w -X main.version=$VERSION -X main.buildTime=$BUILD_TIME" \
            -o "$temp_dir/$binary_name" ./cmd/; then

            # 创建压缩包，解压后目录统一为 kubelet-wuhrai-v2.0.0
            cd "$QUICK_BUILD_DIR"
            # 重命名为统一目录名
            mv "temp-${platform_name}" "${PROJECT_NAME}-${VERSION}"
            tar -czf "${PROJECT_NAME}-${platform_name}-${VERSION}.tar.gz" "${PROJECT_NAME}-${VERSION}/"
            rm -rf "${PROJECT_NAME}-${VERSION}"  # 删除临时目录
            cd ..
            
            log_success "✅ $platform_name 构建完成"
            ((success_count++))
        else
            log_error "❌ $platform_name 构建失败"
        fi
    done
    
    log_info "快速构建完成: $success_count/$total_count 个平台成功"
    
    # 显示结果
    echo
    echo "📦 构建结果:"
    ls -lh "$QUICK_BUILD_DIR"/*.tar.gz 2>/dev/null || log_warning "没有找到构建包"
}

# 主函数
main() {
    echo "============================================"
    echo "  $PROJECT_NAME 快速构建脚本"
    echo "============================================"
    echo
    
    if ! command -v go &> /dev/null; then
        log_error "Go 未安装，请先安装 Go 1.21+"
        exit 1
    fi
    
    quick_build
    
    echo
    log_success "快速构建完成！构建结果位于: $QUICK_BUILD_DIR/"
}

# 脚本入口
if [[ "${BASH_SOURCE[0]}" == "${0}" ]]; then
    main "$@"
fi
