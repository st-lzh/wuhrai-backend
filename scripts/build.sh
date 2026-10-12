#!/bin/bash

# kubelet-wuhrai HTTP服务器构建脚本
# 用于编译和打包kubelet-wuhrai HTTP服务器

set -e

# 颜色定义
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m' # No Color

# 日志函数
log_info() {
    echo -e "${BLUE}[INFO]${NC} $1"
}

log_success() {
    echo -e "${GREEN}[SUCCESS]${NC} $1"
}

log_warning() {
    echo -e "${YELLOW}[WARNING]${NC} $1"
}

log_error() {
    echo -e "${RED}[ERROR]${NC} $1"
}

# 获取版本信息
get_version_info() {
    local version="dev"
    local commit="none"
    local date=$(date -u +"%Y-%m-%dT%H:%M:%SZ")
    
    # 尝试从git获取版本信息
    if command -v git &> /dev/null && git rev-parse --git-dir > /dev/null 2>&1; then
        # 获取最新tag作为版本号
        if git describe --tags --exact-match HEAD > /dev/null 2>&1; then
            version=$(git describe --tags --exact-match HEAD)
        elif git describe --tags > /dev/null 2>&1; then
            version=$(git describe --tags)
        fi
        
        # 获取commit hash
        commit=$(git rev-parse --short HEAD)
        
        # 获取commit时间
        date=$(git log -1 --format=%cI)
    fi
    
    echo "$version $commit $date"
}

# 检查Go环境
check_go_env() {
    log_info "检查Go环境..."
    
    if ! command -v go &> /dev/null; then
        log_error "Go未安装或不在PATH中"
        log_info "请安装Go 1.19或更高版本"
        exit 1
    fi
    
    local go_version=$(go version | awk '{print $3}' | sed 's/go//')
    log_info "Go版本: $go_version"
    
    # 检查Go版本（简单检查）
    local major_version=$(echo "$go_version" | cut -d. -f1)
    local minor_version=$(echo "$go_version" | cut -d. -f2)
    
    if [[ $major_version -lt 1 ]] || [[ $major_version -eq 1 && $minor_version -lt 19 ]]; then
        log_warning "建议使用Go 1.19或更高版本"
    fi
    
    log_success "Go环境检查通过"
}

# 检查依赖
check_dependencies() {
    log_info "检查项目依赖..."
    
    if [[ ! -f "go.mod" ]]; then
        log_error "go.mod文件不存在"
        log_info "请确保在项目根目录运行此脚本"
        exit 1
    fi
    
    # 下载依赖
    log_info "下载Go模块依赖..."
    go mod download
    
    # 整理依赖
    go mod tidy
    
    log_success "依赖检查完成"
}

# 运行测试
run_tests() {
    log_info "运行单元测试..."
    
    if go test -v ./... > /dev/null 2>&1; then
        log_success "所有测试通过"
    else
        log_warning "部分测试失败，但继续构建"
        log_info "运行 'go test -v ./...' 查看详细测试结果"
    fi
}

# 构建二进制文件
build_binary() {
    local target_os="${1:-linux}"
    local target_arch="${2:-amd64}"
    local output_name="kubelet-wuhrai-http"
    
    log_info "构建二进制文件..."
    log_info "目标平台: $target_os/$target_arch"
    
    # 获取版本信息
    local version_info=($(get_version_info))
    local version="${version_info[0]}"
    local commit="${version_info[1]}"
    local date="${version_info[2]}"
    
    log_info "版本信息: $version ($commit) - $date"
    
    # 构建标志
    local ldflags="-w -s"
    ldflags="$ldflags -X 'main.Version=$version'"
    ldflags="$ldflags -X 'main.Commit=$commit'"
    ldflags="$ldflags -X 'main.Date=$date'"
    
    # 如果是交叉编译，添加平台后缀
    if [[ "$target_os" != "$(go env GOOS)" ]] || [[ "$target_arch" != "$(go env GOARCH)" ]]; then
        output_name="${output_name}-${target_os}-${target_arch}"
    fi
    
    # 执行构建
    CGO_ENABLED=0 GOOS="$target_os" GOARCH="$target_arch" go build \
        -ldflags="$ldflags" \
        -a -installsuffix cgo \
        -o "$output_name" \
        ./cmd/
    
    # 检查构建结果
    if [[ -f "$output_name" ]]; then
        local file_size=$(du -h "$output_name" | cut -f1)
        log_success "构建完成: $output_name ($file_size)"
        
        # 显示文件信息
        if command -v file &> /dev/null; then
            log_info "文件信息: $(file "$output_name")"
        fi
        
        # 如果是当前平台，测试运行
        if [[ "$target_os" == "$(go env GOOS)" ]] && [[ "$target_arch" == "$(go env GOARCH)" ]]; then
            log_info "测试二进制文件..."
            if ./"$output_name" --version > /dev/null 2>&1; then
                log_success "二进制文件测试通过"
            else
                log_warning "二进制文件测试失败，但文件已生成"
            fi
        fi
    else
        log_error "构建失败"
        exit 1
    fi
}

# 构建多平台版本
build_multi_platform() {
    log_info "构建多平台版本..."
    
    local platforms=(
        "linux/amd64"
        "linux/arm64"
        "darwin/amd64"
        "darwin/arm64"
        "windows/amd64"
    )
    
    for platform in "${platforms[@]}"; do
        local os=$(echo "$platform" | cut -d'/' -f1)
        local arch=$(echo "$platform" | cut -d'/' -f2)
        
        log_info "构建 $platform..."
        build_binary "$os" "$arch"
    done
    
    log_success "多平台构建完成"
}

# 创建发布包
create_release_package() {
    local version="${1:-dev}"
    
    log_info "创建发布包..."
    
    local package_name="kubelet-wuhrai-http-$version"
    local package_dir="dist/$package_name"
    
    # 创建发布目录
    mkdir -p "$package_dir"/{bin,scripts,config,docs}
    
    # 复制二进制文件
    cp kubelet-wuhrai-http* "$package_dir/bin/" 2>/dev/null || true
    
    # 复制脚本
    cp scripts/*.sh "$package_dir/scripts/"
    chmod +x "$package_dir/scripts"/*.sh
    
    # 复制配置文件
    if [[ -d "config" ]]; then
        cp -r config/* "$package_dir/config/"
    fi
    
    # 复制文档
    cp README.md "$package_dir/docs/" 2>/dev/null || true
    cp LICENSE "$package_dir/docs/" 2>/dev/null || true
    
    # 创建安装说明
    cat > "$package_dir/INSTALL.md" << EOF
# kubelet-wuhrai HTTP服务器安装指南

## 快速安装

1. 解压发布包
2. 运行安装脚本：
   \`\`\`bash
   sudo ./scripts/install.sh
   \`\`\`

3. 配置API密钥：
   \`\`\`bash
   sudo cp /opt/kubelet-wuhrai/config/environment.template /opt/kubelet-wuhrai/config/environment
   sudo nano /opt/kubelet-wuhrai/config/environment
   \`\`\`

4. 启动服务：
   \`\`\`bash
   sudo systemctl enable --now kubelet-wuhrai-http
   \`\`\`

5. 测试服务：
   \`\`\`bash
   curl http://localhost:2081/api/health
   \`\`\`

## 服务管理

- 启动：\`sudo systemctl start kubelet-wuhrai-http\`
- 停止：\`sudo systemctl stop kubelet-wuhrai-http\`
- 重启：\`sudo systemctl restart kubelet-wuhrai-http\`
- 状态：\`sudo systemctl status kubelet-wuhrai-http\`
- 日志：\`sudo journalctl -u kubelet-wuhrai-http -f\`

或使用管理脚本：
\`\`\`bash
sudo ./scripts/manage.sh start
sudo ./scripts/manage.sh status
sudo ./scripts/manage.sh logs -f
\`\`\`

## 卸载

运行卸载脚本：
\`\`\`bash
sudo ./scripts/uninstall.sh
\`\`\`
EOF

    # 创建压缩包
    cd dist
    tar -czf "$package_name.tar.gz" "$package_name"
    cd ..
    
    log_success "发布包创建完成: dist/$package_name.tar.gz"
}

# 清理构建文件
clean_build() {
    log_info "清理构建文件..."
    
    rm -f kubelet-wuhrai-http*
    rm -rf dist/
    
    log_success "清理完成"
}

# 显示帮助信息
show_help() {
    echo "kubelet-wuhrai HTTP服务器构建脚本"
    echo ""
    echo "用法: $0 [命令] [选项]"
    echo ""
    echo "命令:"
    echo "  build [os] [arch]    构建指定平台的二进制文件 (默认: linux amd64)"
    echo "  multi                构建多平台版本"
    echo "  test                 运行测试"
    echo "  package [version]    创建发布包"
    echo "  clean                清理构建文件"
    echo "  all                  执行完整构建流程"
    echo ""
    echo "示例:"
    echo "  $0 build                    # 构建Linux amd64版本"
    echo "  $0 build darwin arm64       # 构建macOS ARM64版本"
    echo "  $0 multi                    # 构建所有平台版本"
    echo "  $0 package v1.0.0           # 创建v1.0.0发布包"
    echo "  $0 all                      # 完整构建流程"
}

# 主函数
main() {
    local command="${1:-build}"
    
    case "$command" in
        build)
            check_go_env
            check_dependencies
            build_binary "${2:-linux}" "${3:-amd64}"
            ;;
        multi)
            check_go_env
            check_dependencies
            build_multi_platform
            ;;
        test)
            check_go_env
            check_dependencies
            run_tests
            ;;
        package)
            local version="${2:-$(get_version_info | cut -d' ' -f1)}"
            create_release_package "$version"
            ;;
        clean)
            clean_build
            ;;
        all)
            check_go_env
            check_dependencies
            run_tests
            build_binary
            local version=$(get_version_info | cut -d' ' -f1)
            create_release_package "$version"
            ;;
        -h|--help|help)
            show_help
            ;;
        *)
            log_error "未知命令: $command"
            echo ""
            show_help
            exit 1
            ;;
    esac
}

# 执行主函数
main "$@"
