#!/bin/bash

# kubelet-wuhrai 跨平台打包脚本
# 支持多种Linux发行版和架构，自动构建并打包

set -e

# 颜色定义
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m' # No Color

# 项目信息
PROJECT_NAME="kubelet-wuhrai"
VERSION="v2.0.0"
BUILD_TIME=$(date +"%Y%m%d_%H%M%S")
BUILD_DIR="builds"
DIST_DIR="release"

# 支持的平台和架构
PLATFORMS=(
    "linux/amd64:linux-amd64"
    "linux/arm64:linux-arm64"
    "linux/386:linux-i386"
    "linux/arm:linux-armv7"
    "darwin/amd64:darwin-amd64"
    "darwin/arm64:darwin-arm64"
    "freebsd/amd64:freebsd-amd64"
    "openbsd/amd64:openbsd-amd64"
    "netbsd/amd64:netbsd-amd64"
)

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

# 检查依赖
check_dependencies() {
    log_info "检查构建依赖..."
    
    if ! command -v go &> /dev/null; then
        log_error "Go 未安装，请先安装 Go 1.21+"
        exit 1
    fi
    
    GO_VERSION=$(go version | awk '{print $3}' | sed 's/go//')
    log_info "Go 版本: $GO_VERSION"
    
    if ! command -v tar &> /dev/null; then
        log_error "tar 命令未找到"
        exit 1
    fi
    
    if ! command -v gzip &> /dev/null; then
        log_error "gzip 命令未找到"
        exit 1
    fi
    
    log_success "依赖检查完成"
}

# 清理旧的构建文件
clean_builds() {
    log_info "清理旧的构建文件..."
    rm -rf "$BUILD_DIR" "$DIST_DIR"
    mkdir -p "$BUILD_DIR" "$DIST_DIR"
    log_success "清理完成"
}

# 构建单个平台
build_platform() {
    local goos=$1
    local goarch=$2
    local platform_name=$3
    
    log_info "构建 $platform_name ($goos/$goarch)..."
    
    local output_dir="$BUILD_DIR/${PROJECT_NAME}-${platform_name}-${VERSION}"
    local binary_name="$PROJECT_NAME"
    
    # 为不同系统设置二进制文件扩展名
    if [[ "$goos" == "windows" ]]; then
        binary_name="${binary_name}.exe"
    fi
    
    mkdir -p "$output_dir"
    
    # 设置环境变量并构建
    export GOOS=$goos
    export GOARCH=$goarch
    export CGO_ENABLED=0
    
    # 构建二进制文件
    if ! go build -ldflags "-s -w -X main.version=$VERSION -X main.buildTime=$BUILD_TIME" \
        -o "$output_dir/$binary_name" ./cmd/; then
        log_error "构建 $platform_name 失败"
        return 1
    fi
    
    # 复制配置文件和文档
    cp -r examples "$output_dir/" 2>/dev/null || true
    cp -r docs "$output_dir/" 2>/dev/null || true
    
    # 创建配置目录
    mkdir -p "$output_dir/config"
    
    # 复制示例配置文件
    if [[ -f "examples/custom-tools.yaml" ]]; then
        cp "examples/custom-tools.yaml" "$output_dir/config/"
    fi
    
    if [[ -f "examples/mcp-config.yaml" ]]; then
        cp "examples/mcp-config.yaml" "$output_dir/config/"
    fi
    
    # 创建安装脚本
    create_install_script "$output_dir" "$goos" "$binary_name"
    
    # 创建README文件
    create_platform_readme "$output_dir" "$platform_name" "$goos" "$goarch"
    
    log_success "构建 $platform_name 完成"
    return 0
}

# 创建安装脚本
create_install_script() {
    local output_dir=$1
    local goos=$2
    local binary_name=$3
    
    local install_script="$output_dir/install.sh"
    
    cat > "$install_script" << 'EOF'
#!/bin/bash

# kubelet-wuhrai 安装脚本

set -e

PROJECT_NAME="kubelet-wuhrai"
INSTALL_DIR="/usr/local/bin"
CONFIG_DIR="$HOME/.config/kubelet-wuhrai"

# 颜色定义
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
RED='\033[0;31m'
NC='\033[0m'

log_info() {
    echo -e "${GREEN}[INFO]${NC} $1"
}

log_warning() {
    echo -e "${YELLOW}[WARNING]${NC} $1"
}

log_error() {
    echo -e "${RED}[ERROR]${NC} $1"
}

# 检查权限
check_permissions() {
    if [[ $EUID -eq 0 ]]; then
        log_warning "以root用户运行安装"
    else
        log_info "以普通用户运行安装，可能需要sudo权限"
    fi
}

# 安装二进制文件
install_binary() {
    local binary_file=""
    
    # 查找二进制文件
    if [[ -f "./$PROJECT_NAME" ]]; then
        binary_file="./$PROJECT_NAME"
    elif [[ -f "./${PROJECT_NAME}.exe" ]]; then
        binary_file="./${PROJECT_NAME}.exe"
    else
        log_error "找不到二进制文件"
        exit 1
    fi
    
    log_info "安装二进制文件到 $INSTALL_DIR"
    
    if [[ $EUID -eq 0 ]]; then
        cp "$binary_file" "$INSTALL_DIR/$PROJECT_NAME"
        chmod +x "$INSTALL_DIR/$PROJECT_NAME"
    else
        sudo cp "$binary_file" "$INSTALL_DIR/$PROJECT_NAME"
        sudo chmod +x "$INSTALL_DIR/$PROJECT_NAME"
    fi
    
    log_info "二进制文件安装完成"
}

# 安装配置文件
install_config() {
    log_info "安装配置文件到 $CONFIG_DIR"
    
    mkdir -p "$CONFIG_DIR"
    
    if [[ -d "./config" ]]; then
        cp -r ./config/* "$CONFIG_DIR/"
    fi
    
    if [[ -d "./examples" ]]; then
        cp -r ./examples "$CONFIG_DIR/"
    fi
    
    log_info "配置文件安装完成"
}

# 主安装流程
main() {
    log_info "开始安装 $PROJECT_NAME"
    
    check_permissions
    install_binary
    install_config
    
    log_info "安装完成！"
    log_info "使用方法: $PROJECT_NAME --help"
    log_info "配置目录: $CONFIG_DIR"
}

main "$@"
EOF
    
    chmod +x "$install_script"
}

# 创建平台特定的README
create_platform_readme() {
    local output_dir=$1
    local platform_name=$2
    local goos=$3
    local goarch=$4
    
    local readme_file="$output_dir/README.md"
    
    cat > "$readme_file" << EOF
# $PROJECT_NAME $VERSION - $platform_name

## 📦 包信息

- **版本**: $VERSION
- **平台**: $platform_name
- **架构**: $goos/$goarch
- **构建时间**: $BUILD_TIME

## 🚀 快速安装

### 自动安装（推荐）
\`\`\`bash
# 运行安装脚本
chmod +x install.sh
./install.sh
\`\`\`

### 手动安装
\`\`\`bash
# 复制二进制文件
sudo cp $PROJECT_NAME /usr/local/bin/

# 设置执行权限
sudo chmod +x /usr/local/bin/$PROJECT_NAME

# 创建配置目录
mkdir -p ~/.config/kubelet-wuhrai
cp -r config/* ~/.config/kubelet-wuhrai/
\`\`\`

## 📋 使用方法

### 基本使用
\`\`\`bash
# 设置API密钥
export DEEPSEEK_API_KEY="your_api_key"

# 基本查询
$PROJECT_NAME --query "version"

# 流式输出
$PROJECT_NAME --stream --query "获取集群状态"

# 交互模式
$PROJECT_NAME --interactive
\`\`\`

### 高级功能
\`\`\`bash
# 自定义工具
$PROJECT_NAME --custom-tools-config ~/.config/kubelet-wuhrai/custom-tools.yaml

# MCP服务器模式
$PROJECT_NAME --mcp-server

# 不同输出格式
$PROJECT_NAME --query "version" --output-format json
\`\`\`

## 📚 文档

详细文档请查看 \`docs/\` 目录：
- [使用指南](docs/USAGE.md)
- [Agent模式指南](docs/AGENT_MODE_GUIDE.md)
- [API调用指南](docs/KUBELET_WUHRAI_API_GUIDE.md)
- [自定义工具指南](docs/CUSTOM_TOOLS_GUIDE.md)

## 🔧 配置

配置文件位置：
- 全局配置: \`/etc/kubelet-wuhrai/\`
- 用户配置: \`~/.config/kubelet-wuhrai/\`

## 🆘 故障排查

如遇问题，请查看：
- [故障排查指南](docs/TROUBLESHOOTING.md)
- [完整测试报告](docs/FINAL_TEST_REPORT.md)

---

*构建时间: $BUILD_TIME*
*版本: $VERSION*
EOF
}

# 打包平台构建结果
package_platform() {
    local platform_name=$1
    
    log_info "打包 $platform_name..."
    
    local build_dir="$BUILD_DIR/${PROJECT_NAME}-${platform_name}-${VERSION}"
    local package_name="${PROJECT_NAME}-${platform_name}-${VERSION}.tar.gz"

    if [[ ! -d "$build_dir" ]]; then
        log_warning "构建目录不存在: $build_dir"
        return 1
    fi

    # 创建压缩包，但解压后目录名统一为 kubelet-wuhrai-v2.0.0
    cd "$BUILD_DIR"
    # 临时重命名目录为统一名称
    cp -r "${PROJECT_NAME}-${platform_name}-${VERSION}" "${PROJECT_NAME}-${VERSION}"
    tar -czf "../$DIST_DIR/$package_name" "${PROJECT_NAME}-${VERSION}/"
    # 删除临时目录
    rm -rf "${PROJECT_NAME}-${VERSION}"
    cd ..
    
    # 计算文件大小和校验和
    local package_path="$DIST_DIR/$package_name"
    local file_size=$(du -h "$package_path" | cut -f1)
    local checksum=$(sha256sum "$package_path" | cut -d' ' -f1)
    
    log_success "打包完成: $package_name ($file_size)"
    echo "$checksum  $package_name" >> "$DIST_DIR/checksums.txt"
    
    return 0
}

# 构建所有平台
build_all_platforms() {
    log_info "开始构建所有平台..."
    
    local success_count=0
    local total_count=${#PLATFORMS[@]}

    for platform_info in "${PLATFORMS[@]}"; do
        local platform=$(echo "$platform_info" | cut -d':' -f1)
        local platform_name=$(echo "$platform_info" | cut -d':' -f2)
        local goos=$(echo "$platform" | cut -d'/' -f1)
        local goarch=$(echo "$platform" | cut -d'/' -f2)
        
        if build_platform "$goos" "$goarch" "$platform_name"; then
            if package_platform "$platform_name"; then
                ((success_count++))
            fi
        fi
        
        echo # 空行分隔
    done
    
    log_info "构建完成: $success_count/$total_count 个平台成功"
}

# 生成构建报告
generate_build_report() {
    log_info "生成构建报告..."
    
    local report_file="$DIST_DIR/build-report.md"
    
    cat > "$report_file" << EOF
# $PROJECT_NAME $VERSION 构建报告

## 📊 构建信息

- **项目**: $PROJECT_NAME
- **版本**: $VERSION
- **构建时间**: $BUILD_TIME
- **构建机器**: $(uname -a)
- **Go版本**: $(go version)

## 📦 构建包列表

EOF
    
    # 添加包列表
    for file in "$DIST_DIR"/*.tar.gz; do
        if [[ -f "$file" ]]; then
            local filename=$(basename "$file")
            local filesize=$(du -h "$file" | cut -f1)
            echo "- **$filename** ($filesize)" >> "$report_file"
        fi
    done
    
    cat >> "$report_file" << EOF

## 🔐 校验和

\`\`\`
$(cat "$DIST_DIR/checksums.txt" 2>/dev/null || echo "无校验和文件")
\`\`\`

## 📋 使用说明

1. 下载对应平台的压缩包
2. 解压: \`tar -xzf kubelet-wuhrai-<platform>-$VERSION.tar.gz\`
3. 运行安装脚本: \`./install.sh\`
4. 或手动安装二进制文件到系统路径

---

*生成时间: $(date)*
EOF
    
    log_success "构建报告生成完成: $report_file"
}

# 主函数
main() {
    echo "=================================================="
    echo "  $PROJECT_NAME $VERSION 跨平台构建脚本"
    echo "=================================================="
    echo
    
    check_dependencies
    clean_builds
    build_all_platforms
    generate_build_report
    
    echo
    log_success "所有构建任务完成！"
    log_info "构建结果位于: $DIST_DIR/"
    log_info "查看构建报告: $DIST_DIR/build-report.md"
    
    # 显示最终结果
    echo
    echo "📦 构建包列表:"
    ls -lh "$DIST_DIR"/*.tar.gz 2>/dev/null || log_warning "没有找到构建包"
}

# 脚本入口
if [[ "${BASH_SOURCE[0]}" == "${0}" ]]; then
    main "$@"
fi
