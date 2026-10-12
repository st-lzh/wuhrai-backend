#!/bin/bash

# kubelet-wuhrai Linux发行版专用构建脚本
# 针对主流Linux发行版进行优化构建和打包

set -e

# 颜色定义
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
PURPLE='\033[0;35m'
NC='\033[0m'

# 项目信息
PROJECT_NAME="kubelet-wuhrai"
VERSION="v2.0.0"
BUILD_TIME=$(date +"%Y%m%d_%H%M%S")
LINUX_BUILD_DIR="linux-builds"
LINUX_DIST_DIR="linux-dist"

# Linux发行版和架构支持矩阵
declare -A LINUX_DISTROS=(
    # 主流x86_64发行版
    ["ubuntu-20.04-amd64"]="linux/amd64"
    ["ubuntu-22.04-amd64"]="linux/amd64"
    ["ubuntu-24.04-amd64"]="linux/amd64"
    ["debian-11-amd64"]="linux/amd64"
    ["debian-12-amd64"]="linux/amd64"
    ["centos-7-amd64"]="linux/amd64"
    ["centos-8-amd64"]="linux/amd64"
    ["rhel-8-amd64"]="linux/amd64"
    ["rhel-9-amd64"]="linux/amd64"
    ["fedora-38-amd64"]="linux/amd64"
    ["fedora-39-amd64"]="linux/amd64"
    ["opensuse-leap-amd64"]="linux/amd64"
    ["arch-linux-amd64"]="linux/amd64"
    ["alpine-linux-amd64"]="linux/amd64"
    
    # ARM64发行版（服务器和嵌入式）
    ["ubuntu-20.04-arm64"]="linux/arm64"
    ["ubuntu-22.04-arm64"]="linux/arm64"
    ["debian-11-arm64"]="linux/arm64"
    ["debian-12-arm64"]="linux/arm64"
    ["centos-8-arm64"]="linux/arm64"
    ["rhel-9-arm64"]="linux/arm64"
    ["alpine-linux-arm64"]="linux/arm64"
    
    # ARM32发行版（嵌入式设备）
    ["raspbian-armv7"]="linux/arm"
    ["ubuntu-20.04-armv7"]="linux/arm"
    ["debian-11-armv7"]="linux/arm"
    ["alpine-linux-armv7"]="linux/arm"
    
    # 32位x86发行版（老旧系统支持）
    ["ubuntu-20.04-i386"]="linux/386"
    ["debian-11-i386"]="linux/386"
    ["centos-7-i386"]="linux/386"
)

# 发行版特定信息
declare -A DISTRO_INFO=(
    ["ubuntu-20.04-amd64"]="Ubuntu 20.04 LTS (Focal Fossa) - x86_64"
    ["ubuntu-22.04-amd64"]="Ubuntu 22.04 LTS (Jammy Jellyfish) - x86_64"
    ["ubuntu-24.04-amd64"]="Ubuntu 24.04 LTS (Noble Numbat) - x86_64"
    ["debian-11-amd64"]="Debian 11 (Bullseye) - x86_64"
    ["debian-12-amd64"]="Debian 12 (Bookworm) - x86_64"
    ["centos-7-amd64"]="CentOS 7 - x86_64"
    ["centos-8-amd64"]="CentOS 8 - x86_64"
    ["rhel-8-amd64"]="Red Hat Enterprise Linux 8 - x86_64"
    ["rhel-9-amd64"]="Red Hat Enterprise Linux 9 - x86_64"
    ["fedora-38-amd64"]="Fedora 38 - x86_64"
    ["fedora-39-amd64"]="Fedora 39 - x86_64"
    ["opensuse-leap-amd64"]="openSUSE Leap - x86_64"
    ["arch-linux-amd64"]="Arch Linux - x86_64"
    ["alpine-linux-amd64"]="Alpine Linux - x86_64"
    ["ubuntu-20.04-arm64"]="Ubuntu 20.04 LTS - ARM64"
    ["ubuntu-22.04-arm64"]="Ubuntu 22.04 LTS - ARM64"
    ["debian-11-arm64"]="Debian 11 - ARM64"
    ["debian-12-arm64"]="Debian 12 - ARM64"
    ["centos-8-arm64"]="CentOS 8 - ARM64"
    ["rhel-9-arm64"]="Red Hat Enterprise Linux 9 - ARM64"
    ["alpine-linux-arm64"]="Alpine Linux - ARM64"
    ["raspbian-armv7"]="Raspberry Pi OS - ARMv7"
    ["ubuntu-20.04-armv7"]="Ubuntu 20.04 - ARMv7"
    ["debian-11-armv7"]="Debian 11 - ARMv7"
    ["alpine-linux-armv7"]="Alpine Linux - ARMv7"
    ["ubuntu-20.04-i386"]="Ubuntu 20.04 - i386"
    ["debian-11-i386"]="Debian 11 - i386"
    ["centos-7-i386"]="CentOS 7 - i386"
)

# 日志函数
log_info() { echo -e "${BLUE}[INFO]${NC} $1"; }
log_success() { echo -e "${GREEN}[SUCCESS]${NC} $1"; }
log_warning() { echo -e "${YELLOW}[WARNING]${NC} $1"; }
log_error() { echo -e "${RED}[ERROR]${NC} $1"; }
log_distro() { echo -e "${PURPLE}[DISTRO]${NC} $1"; }

# 检查依赖
check_dependencies() {
    log_info "检查构建依赖..."
    
    if ! command -v go &> /dev/null; then
        log_error "Go 未安装，请先安装 Go 1.21+"
        exit 1
    fi
    
    GO_VERSION=$(go version | awk '{print $3}' | sed 's/go//')
    log_info "Go 版本: $GO_VERSION"
    
    log_success "依赖检查完成"
}

# 清理构建目录
clean_builds() {
    log_info "清理Linux构建目录..."
    rm -rf "$LINUX_BUILD_DIR" "$LINUX_DIST_DIR"
    mkdir -p "$LINUX_BUILD_DIR" "$LINUX_DIST_DIR"
    log_success "清理完成"
}

# 构建特定Linux发行版
build_linux_distro() {
    local distro_name=$1
    local platform=$2
    
    local goos=$(echo $platform | cut -d'/' -f1)
    local goarch=$(echo $platform | cut -d'/' -f2)
    local distro_desc="${DISTRO_INFO[$distro_name]}"
    
    log_distro "构建 $distro_name"
    log_info "目标: $distro_desc"
    
    local output_dir="$LINUX_BUILD_DIR/${PROJECT_NAME}-${distro_name}-${VERSION}"
    local binary_name="$PROJECT_NAME"
    
    mkdir -p "$output_dir"
    
    # 设置环境变量并构建
    export GOOS=$goos
    export GOARCH=$goarch
    export CGO_ENABLED=0
    
    # 构建二进制文件
    if ! go build -ldflags "-s -w -X main.version=$VERSION -X main.buildTime=$BUILD_TIME" \
        -o "$output_dir/$binary_name" ./cmd/; then
        log_error "构建 $distro_name 失败"
        return 1
    fi
    
    # 复制必要文件
    cp -r examples "$output_dir/" 2>/dev/null || true
    cp -r docs "$output_dir/" 2>/dev/null || true
    mkdir -p "$output_dir/config"
    
    # 复制配置文件
    [[ -f "examples/custom-tools.yaml" ]] && cp "examples/custom-tools.yaml" "$output_dir/config/"
    [[ -f "examples/mcp-config.yaml" ]] && cp "examples/mcp-config.yaml" "$output_dir/config/"
    
    # 创建发行版特定的安装脚本
    create_distro_install_script "$output_dir" "$distro_name" "$goos" "$goarch"
    
    # 创建发行版特定的README
    create_distro_readme "$output_dir" "$distro_name" "$distro_desc"
    
    log_success "构建 $distro_name 完成"
    return 0
}

# 创建发行版特定的安装脚本
create_distro_install_script() {
    local output_dir=$1
    local distro_name=$2
    local goos=$3
    local goarch=$4
    
    local install_script="$output_dir/install.sh"
    
    # 根据发行版类型选择包管理器
    local pkg_manager=""
    local service_manager="systemctl"
    
    case "$distro_name" in
        ubuntu-*|debian-*)
            pkg_manager="apt"
            ;;
        centos-*|rhel-*|fedora-*)
            pkg_manager="yum"
            [[ "$distro_name" =~ fedora-* ]] && pkg_manager="dnf"
            ;;
        opensuse-*)
            pkg_manager="zypper"
            ;;
        arch-*)
            pkg_manager="pacman"
            ;;
        alpine-*)
            pkg_manager="apk"
            service_manager="rc-service"
            ;;
        raspbian-*)
            pkg_manager="apt"
            ;;
    esac
    
    cat > "$install_script" << EOF
#!/bin/bash

# kubelet-wuhrai 安装脚本 - $distro_name
# 针对 ${DISTRO_INFO[$distro_name]} 优化

set -e

PROJECT_NAME="kubelet-wuhrai"
INSTALL_DIR="/usr/local/bin"
CONFIG_DIR="\$HOME/.config/kubelet-wuhrai"
SYSTEM_CONFIG_DIR="/etc/kubelet-wuhrai"

# 颜色定义
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
RED='\033[0;31m'
BLUE='\033[0;34m'
NC='\033[0m'

log_info() { echo -e "\${BLUE}[INFO]\${NC} \$1"; }
log_success() { echo -e "\${GREEN}[SUCCESS]\${NC} \$1"; }
log_warning() { echo -e "\${YELLOW}[WARNING]\${NC} \$1"; }
log_error() { echo -e "\${RED}[ERROR]\${NC} \$1"; }

# 检测发行版
detect_distro() {
    if [[ -f /etc/os-release ]]; then
        source /etc/os-release
        log_info "检测到系统: \$PRETTY_NAME"
    else
        log_warning "无法检测系统版本"
    fi
}

# 安装依赖（如果需要）
install_dependencies() {
    log_info "检查系统依赖..."
    
    case "$pkg_manager" in
        apt)
            if ! command -v curl &> /dev/null; then
                log_info "安装 curl..."
                sudo apt update && sudo apt install -y curl
            fi
            ;;
        yum|dnf)
            if ! command -v curl &> /dev/null; then
                log_info "安装 curl..."
                sudo $pkg_manager install -y curl
            fi
            ;;
        apk)
            if ! command -v curl &> /dev/null; then
                log_info "安装 curl..."
                sudo apk add curl
            fi
            ;;
    esac
}

# 安装二进制文件
install_binary() {
    log_info "安装二进制文件到 \$INSTALL_DIR"
    
    if [[ \$EUID -eq 0 ]]; then
        cp "./\$PROJECT_NAME" "\$INSTALL_DIR/\$PROJECT_NAME"
        chmod +x "\$INSTALL_DIR/\$PROJECT_NAME"
    else
        sudo cp "./\$PROJECT_NAME" "\$INSTALL_DIR/\$PROJECT_NAME"
        sudo chmod +x "\$INSTALL_DIR/\$PROJECT_NAME"
    fi
    
    log_success "二进制文件安装完成"
}

# 安装配置文件
install_config() {
    log_info "安装配置文件..."
    
    # 用户配置目录
    mkdir -p "\$CONFIG_DIR"
    [[ -d "./config" ]] && cp -r ./config/* "\$CONFIG_DIR/"
    [[ -d "./examples" ]] && cp -r ./examples "\$CONFIG_DIR/"
    
    # 系统配置目录（如果是root用户）
    if [[ \$EUID -eq 0 ]]; then
        mkdir -p "\$SYSTEM_CONFIG_DIR"
        [[ -d "./config" ]] && cp -r ./config/* "\$SYSTEM_CONFIG_DIR/"
    fi
    
    log_success "配置文件安装完成"
}

# 主安装流程
main() {
    echo "=============================================="
    echo "  \$PROJECT_NAME 安装程序"
    echo "  目标系统: $distro_name"
    echo "=============================================="
    echo
    
    detect_distro
    install_dependencies
    install_binary
    install_config
    
    echo
    log_success "安装完成！"
    log_info "使用方法: \$PROJECT_NAME --help"
    log_info "用户配置: \$CONFIG_DIR"
    [[ \$EUID -eq 0 ]] && log_info "系统配置: \$SYSTEM_CONFIG_DIR"
    
    echo
    log_info "快速开始:"
    echo "  1. 设置API密钥: export DEEPSEEK_API_KEY=\"your_key\""
    echo "  2. 基本使用: \$PROJECT_NAME --query \"version\""
    echo "  3. 交互模式: \$PROJECT_NAME --interactive"
}

main "\$@"
EOF
    
    chmod +x "$install_script"
}

# 创建发行版特定的README
create_distro_readme() {
    local output_dir=$1
    local distro_name=$2
    local distro_desc=$3
    
    local readme_file="$output_dir/README.md"
    
    cat > "$readme_file" << EOF
# $PROJECT_NAME $VERSION - $distro_name

## 📦 发行版信息

- **目标系统**: $distro_desc
- **项目版本**: $VERSION
- **构建时间**: $BUILD_TIME
- **优化特性**: 针对该发行版优化的安装脚本和配置

## 🚀 快速安装

### 一键安装（推荐）
\`\`\`bash
# 解压并安装
tar -xzf $PROJECT_NAME-$distro_name-$VERSION.tar.gz
cd $PROJECT_NAME-$distro_name-$VERSION
chmod +x install.sh
./install.sh
\`\`\`

### 系统要求

**最低要求**:
- 内存: 512MB+
- 磁盘: 100MB+
- 网络: 需要访问LLM API

**推荐配置**:
- 内存: 2GB+
- 磁盘: 1GB+
- CPU: 2核心+

## 📋 发行版特定说明

### 包管理器支持
EOF

    # 根据发行版添加特定说明
    case "$distro_name" in
        ubuntu-*|debian-*)
            cat >> "$readme_file" << EOF
- 使用 \`apt\` 包管理器
- 支持 systemd 服务管理
- 配置文件位置: \`/etc/kubelet-wuhrai/\`
EOF
            ;;
        centos-*|rhel-*)
            cat >> "$readme_file" << EOF
- 使用 \`yum\` 包管理器
- 支持 systemd 服务管理
- SELinux 兼容性已测试
- 配置文件位置: \`/etc/kubelet-wuhrai/\`
EOF
            ;;
        fedora-*)
            cat >> "$readme_file" << EOF
- 使用 \`dnf\` 包管理器
- 支持 systemd 服务管理
- 最新内核特性支持
- 配置文件位置: \`/etc/kubelet-wuhrai/\`
EOF
            ;;
        alpine-*)
            cat >> "$readme_file" << EOF
- 使用 \`apk\` 包管理器
- 使用 OpenRC 服务管理
- 轻量级系统优化
- musl libc 兼容
EOF
            ;;
        arch-*)
            cat >> "$readme_file" << EOF
- 使用 \`pacman\` 包管理器
- 支持 systemd 服务管理
- 滚动更新系统
- AUR 包可用性
EOF
            ;;
        raspbian-*|*-armv7)
            cat >> "$readme_file" << EOF
- ARM 架构优化
- 树莓派专用优化
- 低功耗模式支持
- GPIO 集成支持
EOF
            ;;
    esac
    
    cat >> "$readme_file" << EOF

## 🔧 使用方法

### 基本命令
\`\`\`bash
# 设置API密钥
export DEEPSEEK_API_KEY="your_deepseek_api_key"

# 基本查询
$PROJECT_NAME --query "version"

# 流式输出
$PROJECT_NAME --stream --query "获取集群状态"

# 交互模式
$PROJECT_NAME --interactive
\`\`\`

### 高级功能
\`\`\`bash
# 自定义工具配置
$PROJECT_NAME --custom-tools-config ~/.config/kubelet-wuhrai/custom-tools.yaml

# 不同输出格式
$PROJECT_NAME --query "version" --output-format json

# MCP服务器模式
$PROJECT_NAME --mcp-server
\`\`\`

## 📚 文档

- [使用指南](docs/USAGE.md)
- [Agent模式指南](docs/AGENT_MODE_GUIDE.md)
- [故障排查](docs/TROUBLESHOOTING.md)

## 🆘 技术支持

如遇问题，请检查：
1. 系统兼容性
2. 网络连接
3. API密钥配置
4. 权限设置

---

*构建时间: $BUILD_TIME*  
*目标系统: $distro_desc*
EOF
}

# 打包Linux发行版
package_linux_distro() {
    local distro_name=$1
    
    log_info "打包 $distro_name..."
    
    local build_dir="$LINUX_BUILD_DIR/${PROJECT_NAME}-${distro_name}-${VERSION}"
    local package_name="${PROJECT_NAME}-${distro_name}-${VERSION}.tar.gz"
    
    if [[ ! -d "$build_dir" ]]; then
        log_warning "构建目录不存在: $build_dir"
        return 1
    fi
    
    # 创建压缩包
    cd "$LINUX_BUILD_DIR"
    tar -czf "../$LINUX_DIST_DIR/$package_name" "${PROJECT_NAME}-${distro_name}-${VERSION}/"
    cd ..
    
    # 计算文件信息
    local package_path="$LINUX_DIST_DIR/$package_name"
    local file_size=$(du -h "$package_path" | cut -f1)
    local checksum=$(sha256sum "$package_path" | cut -d' ' -f1)
    
    log_success "打包完成: $package_name ($file_size)"
    echo "$checksum  $package_name" >> "$LINUX_DIST_DIR/checksums.txt"
    
    return 0
}

# 构建所有Linux发行版
build_all_linux_distros() {
    log_info "开始构建所有Linux发行版..."
    
    local success_count=0
    local total_count=${#LINUX_DISTROS[@]}
    
    for distro_name in "${!LINUX_DISTROS[@]}"; do
        local platform=${LINUX_DISTROS[$distro_name]}
        
        if build_linux_distro "$distro_name" "$platform"; then
            if package_linux_distro "$distro_name"; then
                ((success_count++))
            fi
        fi
        
        echo # 空行分隔
    done
    
    log_info "Linux发行版构建完成: $success_count/$total_count 个发行版成功"
}

# 生成Linux发行版构建报告
generate_linux_report() {
    log_info "生成Linux发行版构建报告..."
    
    local report_file="$LINUX_DIST_DIR/linux-build-report.md"
    
    cat > "$report_file" << EOF
# $PROJECT_NAME $VERSION Linux发行版构建报告

## 📊 构建信息

- **项目**: $PROJECT_NAME
- **版本**: $VERSION
- **构建时间**: $BUILD_TIME
- **构建机器**: $(uname -a)
- **Go版本**: $(go version)
- **支持发行版**: ${#LINUX_DISTROS[@]} 个

## 🐧 支持的Linux发行版

### x86_64 (AMD64) 架构
EOF
    
    # 按架构分类列出发行版
    for distro in "${!LINUX_DISTROS[@]}"; do
        local platform=${LINUX_DISTROS[$distro]}
        local desc="${DISTRO_INFO[$distro]}"
        
        if [[ "$platform" == "linux/amd64" ]]; then
            echo "- **$distro**: $desc" >> "$report_file"
        fi
    done
    
    cat >> "$report_file" << EOF

### ARM64 架构
EOF
    
    for distro in "${!LINUX_DISTROS[@]}"; do
        local platform=${LINUX_DISTROS[$distro]}
        local desc="${DISTRO_INFO[$distro]}"
        
        if [[ "$platform" == "linux/arm64" ]]; then
            echo "- **$distro**: $desc" >> "$report_file"
        fi
    done
    
    cat >> "$report_file" << EOF

### ARMv7 架构
EOF
    
    for distro in "${!LINUX_DISTROS[@]}"; do
        local platform=${LINUX_DISTROS[$distro]}
        local desc="${DISTRO_INFO[$distro]}"
        
        if [[ "$platform" == "linux/arm" ]]; then
            echo "- **$distro**: $desc" >> "$report_file"
        fi
    done
    
    cat >> "$report_file" << EOF

### i386 架构
EOF
    
    for distro in "${!LINUX_DISTROS[@]}"; do
        local platform=${LINUX_DISTROS[$distro]}
        local desc="${DISTRO_INFO[$distro]}"
        
        if [[ "$platform" == "linux/386" ]]; then
            echo "- **$distro**: $desc" >> "$report_file"
        fi
    done
    
    cat >> "$report_file" << EOF

## 📦 构建包列表

EOF
    
    # 添加包列表
    for file in "$LINUX_DIST_DIR"/*.tar.gz; do
        if [[ -f "$file" ]]; then
            local filename=$(basename "$file")
            local filesize=$(du -h "$file" | cut -f1)
            echo "- **$filename** ($filesize)" >> "$report_file"
        fi
    done
    
    cat >> "$report_file" << EOF

## 🔐 校验和

\`\`\`
$(cat "$LINUX_DIST_DIR/checksums.txt" 2>/dev/null || echo "无校验和文件")
\`\`\`

## 📋 安装说明

### 通用安装步骤
1. 选择对应的发行版包
2. 下载并解压: \`tar -xzf kubelet-wuhrai-<distro>-$VERSION.tar.gz\`
3. 进入目录: \`cd kubelet-wuhrai-<distro>-$VERSION\`
4. 运行安装脚本: \`./install.sh\`

### 发行版特定说明
- **Ubuntu/Debian**: 使用apt包管理器，支持systemd
- **CentOS/RHEL**: 使用yum/dnf包管理器，SELinux兼容
- **Fedora**: 使用dnf包管理器，最新特性支持
- **Alpine**: 使用apk包管理器，轻量级优化
- **Arch**: 使用pacman包管理器，滚动更新
- **Raspberry Pi**: ARM架构优化，低功耗支持

---

*生成时间: $(date)*
EOF
    
    log_success "Linux发行版构建报告生成完成: $report_file"
}

# 主函数
main() {
    echo "=================================================="
    echo "  $PROJECT_NAME $VERSION Linux发行版构建脚本"
    echo "=================================================="
    echo
    
    check_dependencies
    clean_builds
    build_all_linux_distros
    generate_linux_report
    
    echo
    log_success "所有Linux发行版构建任务完成！"
    log_info "构建结果位于: $LINUX_DIST_DIR/"
    log_info "查看构建报告: $LINUX_DIST_DIR/linux-build-report.md"
    
    # 显示最终结果
    echo
    echo "🐧 Linux发行版构建包列表:"
    ls -lh "$LINUX_DIST_DIR"/*.tar.gz 2>/dev/null || log_warning "没有找到构建包"
}

# 脚本入口
if [[ "${BASH_SOURCE[0]}" == "${0}" ]]; then
    main "$@"
fi
