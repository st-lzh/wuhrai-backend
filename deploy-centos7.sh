#!/bin/bash

# kubelet-wuhrai CentOS 7.9 专用构建和部署脚本
# 构建 -> 打包 -> 自动部署到服务器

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

# 服务器信息
SERVER_IP="${SERVER_IP:-106.12.150.207}"
SERVER_USER="root"
SERVER_PASSWORD="Fuckyou0k?"
SERVER_PATH="/usr/local/bin"

# 构建信息
CENTOS_BUILD_DIR="centos7-build"
CENTOS_PACKAGE_DIR="centos7-package"
PLATFORM="linux/amd64"
PACKAGE_NAME="${PROJECT_NAME}-centos7.9-${VERSION}"

# 日志函数
log_info() { echo -e "${BLUE}[INFO]${NC} $1"; }
log_success() { echo -e "${GREEN}[SUCCESS]${NC} $1"; }
log_warning() { echo -e "${YELLOW}[WARNING]${NC} $1"; }
log_error() { echo -e "${RED}[ERROR]${NC} $1"; }
log_deploy() { echo -e "${PURPLE}[DEPLOY]${NC} $1"; }

# 检查依赖
check_dependencies() {
    log_info "检查构建和部署依赖..."
    
    # 检查Go
    if ! command -v go &> /dev/null; then
        log_error "Go 未安装，请先安装 Go 1.21+"
        exit 1
    fi
    
    # 检查sshpass (用于自动SSH登录)
    if ! command -v sshpass &> /dev/null; then
        log_warning "sshpass 未安装，将使用手动部署模式"
        USE_MANUAL_DEPLOY=true
    else
        USE_MANUAL_DEPLOY=false
    fi
    
    # 检查ssh
    if ! command -v ssh &> /dev/null; then
        log_error "SSH 客户端未安装"
        exit 1
    fi
    
    GO_VERSION=$(go version | awk '{print $3}' | sed 's/go//')
    log_info "Go 版本: $GO_VERSION"
    log_success "依赖检查完成"
}

# 清理构建目录
clean_build() {
    log_info "清理CentOS构建目录..."
    rm -rf "$CENTOS_BUILD_DIR" "$CENTOS_PACKAGE_DIR"
    mkdir -p "$CENTOS_BUILD_DIR" "$CENTOS_PACKAGE_DIR"
    log_success "清理完成"
}

# 构建CentOS 7.9版本
build_centos7() {
    log_info "构建CentOS 7.9专用版本..."
    
    local output_dir="$CENTOS_BUILD_DIR/${PACKAGE_NAME}"
    local binary_name="$PROJECT_NAME"
    
    mkdir -p "$output_dir"
    
    # 设置环境变量构建Linux AMD64版本
    export GOOS=linux
    export GOARCH=amd64
    export CGO_ENABLED=0
    
    log_info "编译二进制文件 (linux/amd64)..."
    if ! go build -ldflags "-s -w -X main.version=$VERSION -X main.buildTime=$BUILD_TIME" \
        -o "$output_dir/$binary_name" ./cmd/; then
        log_error "构建失败"
        exit 1
    fi
    
    # 复制必要文件
    log_info "复制配置文件和文档..."
    cp -r examples "$output_dir/" 2>/dev/null || true
    cp -r docs "$output_dir/" 2>/dev/null || true
    mkdir -p "$output_dir/config"
    
    # 复制配置文件
    [[ -f "examples/custom-tools.yaml" ]] && cp "examples/custom-tools.yaml" "$output_dir/config/"
    [[ -f "examples/mcp-config.yaml" ]] && cp "examples/mcp-config.yaml" "$output_dir/config/"
    
    # 创建CentOS 7.9专用安装脚本
    create_centos7_install_script "$output_dir"
    
    # 创建CentOS 7.9专用README
    create_centos7_readme "$output_dir"
    
    log_success "CentOS 7.9版本构建完成"
}

# 创建CentOS 7.9专用安装脚本
create_centos7_install_script() {
    local output_dir=$1
    local install_script="$output_dir/install.sh"
    
    cat > "$install_script" << 'EOF'
#!/bin/bash

# kubelet-wuhrai CentOS 7.9 专用安装脚本

set -e

PROJECT_NAME="kubelet-wuhrai"
INSTALL_DIR="/usr/local/bin"
CONFIG_DIR="$HOME/.config/kubelet-wuhrai"
SYSTEM_CONFIG_DIR="/etc/kubelet-wuhrai"

# 颜色定义
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
RED='\033[0;31m'
BLUE='\033[0;34m'
NC='\033[0m'

log_info() { echo -e "${BLUE}[INFO]${NC} $1"; }
log_success() { echo -e "${GREEN}[SUCCESS]${NC} $1"; }
log_warning() { echo -e "${YELLOW}[WARNING]${NC} $1"; }
log_error() { echo -e "${RED}[ERROR]${NC} $1"; }

# 检测系统
detect_system() {
    if [[ -f /etc/centos-release ]]; then
        local version=$(cat /etc/centos-release | grep -oE '[0-9]+\.[0-9]+')
        log_info "检测到 CentOS $version"
        if [[ "$version" =~ ^7\. ]]; then
            log_success "CentOS 7.x 系统，完全兼容"
        else
            log_warning "非CentOS 7.x系统，可能存在兼容性问题"
        fi
    else
        log_warning "非CentOS系统，但应该可以正常运行"
    fi
}

# 安装依赖
install_dependencies() {
    log_info "检查和安装系统依赖..."
    
    # 检查curl
    if ! command -v curl &> /dev/null; then
        log_info "安装 curl..."
        yum install -y curl
    fi
    
    # 检查wget
    if ! command -v wget &> /dev/null; then
        log_info "安装 wget..."
        yum install -y wget
    fi
    
    log_success "依赖检查完成"
}

# 安装二进制文件
install_binary() {
    log_info "安装二进制文件到 $INSTALL_DIR"
    
    # 备份旧版本
    if [[ -f "$INSTALL_DIR/$PROJECT_NAME" ]]; then
        log_info "备份旧版本..."
        cp "$INSTALL_DIR/$PROJECT_NAME" "$INSTALL_DIR/${PROJECT_NAME}.backup.$(date +%Y%m%d_%H%M%S)"
    fi
    
    # 安装新版本
    cp "./$PROJECT_NAME" "$INSTALL_DIR/$PROJECT_NAME"
    chmod +x "$INSTALL_DIR/$PROJECT_NAME"
    
    log_success "二进制文件安装完成"
}

# 安装配置文件
install_config() {
    log_info "安装配置文件..."
    
    # 用户配置目录
    mkdir -p "$CONFIG_DIR"
    [[ -d "./config" ]] && cp -r ./config/* "$CONFIG_DIR/"
    [[ -d "./examples" ]] && cp -r ./examples "$CONFIG_DIR/"
    
    # 系统配置目录
    if [[ $EUID -eq 0 ]]; then
        mkdir -p "$SYSTEM_CONFIG_DIR"
        [[ -d "./config" ]] && cp -r ./config/* "$SYSTEM_CONFIG_DIR/"
        log_info "系统配置安装到: $SYSTEM_CONFIG_DIR"
    fi
    
    log_success "配置文件安装完成"
}

# 创建systemd服务 (可选)
create_systemd_service() {
    if [[ $EUID -eq 0 ]] && command -v systemctl &> /dev/null; then
        log_info "创建systemd服务文件..."
        
        cat > /etc/systemd/system/kubelet-wuhrai-mcp.service << EOSERVICE
[Unit]
Description=kubelet-wuhrai MCP Server
After=network.target

[Service]
Type=simple
User=root
ExecStart=$INSTALL_DIR/$PROJECT_NAME --mcp-server
Restart=always
RestartSec=5
Environment=DEEPSEEK_API_KEY=your_api_key_here

[Install]
WantedBy=multi-user.target
EOSERVICE
        
        systemctl daemon-reload
        log_info "systemd服务已创建: kubelet-wuhrai-mcp.service"
        log_info "启用服务: systemctl enable kubelet-wuhrai-mcp"
        log_info "启动服务: systemctl start kubelet-wuhrai-mcp"
    fi
}

# 主安装流程
main() {
    echo "=============================================="
    echo "  kubelet-wuhrai CentOS 7.9 安装程序"
    echo "=============================================="
    echo
    
    detect_system
    install_dependencies
    install_binary
    install_config
    create_systemd_service
    
    echo
    log_success "安装完成！"
    log_info "二进制文件: $INSTALL_DIR/$PROJECT_NAME"
    log_info "用户配置: $CONFIG_DIR"
    [[ $EUID -eq 0 ]] && log_info "系统配置: $SYSTEM_CONFIG_DIR"
    
    echo
    log_info "快速开始:"
    echo "  1. 设置API密钥: export DEEPSEEK_API_KEY=\"your_key\""
    echo "  2. 基本使用: $PROJECT_NAME --query \"version\""
    echo "  3. 交互模式: $PROJECT_NAME --interactive"
    echo "  4. MCP服务器: $PROJECT_NAME --mcp-server"
    
    echo
    log_info "验证安装:"
    $INSTALL_DIR/$PROJECT_NAME --version
}

main "$@"
EOF
    
    chmod +x "$install_script"
}

# 创建CentOS 7.9专用README
create_centos7_readme() {
    local output_dir=$1
    local readme_file="$output_dir/README.md"
    
    cat > "$readme_file" << EOF
# kubelet-wuhrai $VERSION - CentOS 7.9 专用版

## 📦 版本信息

- **目标系统**: CentOS 7.9 (Linux x86_64)
- **项目版本**: $VERSION
- **构建时间**: $BUILD_TIME
- **优化特性**: 针对CentOS 7.9优化，包含systemd服务支持

## 🚀 快速安装

### 自动安装 (推荐)
\`\`\`bash
# 运行安装脚本
chmod +x install.sh
./install.sh
\`\`\`

### 手动安装
\`\`\`bash
# 复制二进制文件
cp kubelet-wuhrai /usr/local/bin/
chmod +x /usr/local/bin/kubelet-wuhrai

# 创建配置目录
mkdir -p ~/.config/kubelet-wuhrai
cp -r config/* ~/.config/kubelet-wuhrai/
\`\`\`

## 🔧 CentOS 7.9 特性

### 系统兼容性
- ✅ CentOS 7.x 完全兼容
- ✅ RHEL 7.x 兼容
- ✅ systemd 服务支持
- ✅ yum 包管理器集成
- ✅ SELinux 兼容

### 服务管理
\`\`\`bash
# 启用MCP服务器模式
systemctl enable kubelet-wuhrai-mcp
systemctl start kubelet-wuhrai-mcp

# 查看服务状态
systemctl status kubelet-wuhrai-mcp

# 查看日志
journalctl -u kubelet-wuhrai-mcp -f
\`\`\`

## 📋 使用方法

### 基本命令
\`\`\`bash
# 设置API密钥
export DEEPSEEK_API_KEY="your_deepseek_api_key"

# 基本查询
kubelet-wuhrai --query "获取所有pod"

# 流式输出
kubelet-wuhrai --stream --query "检查集群状态"

# 交互模式
kubelet-wuhrai --interactive
\`\`\`

### 服务器模式
\`\`\`bash
# MCP服务器模式
kubelet-wuhrai --mcp-server

# 后台运行
nohup kubelet-wuhrai --mcp-server > /var/log/kubelet-wuhrai.log 2>&1 &
\`\`\`

## 🔍 故障排查

### 常见问题
1. **权限问题**: 确保以root用户安装
2. **网络问题**: 检查防火墙和SELinux设置
3. **API密钥**: 确保正确设置环境变量

### 日志查看
\`\`\`bash
# 查看系统日志
tail -f /var/log/messages | grep kubelet-wuhrai

# 查看服务日志
journalctl -u kubelet-wuhrai-mcp -f
\`\`\`

---

*构建时间: $BUILD_TIME*  
*目标系统: CentOS 7.9 (Linux x86_64)*
EOF
}

# 打包CentOS版本
package_centos7() {
    log_info "打包CentOS 7.9版本..."
    
    local build_dir="$CENTOS_BUILD_DIR/${PACKAGE_NAME}"
    local package_file="$CENTOS_PACKAGE_DIR/${PACKAGE_NAME}.tar.gz"
    
    if [[ ! -d "$build_dir" ]]; then
        log_error "构建目录不存在: $build_dir"
        exit 1
    fi
    
    # 创建压缩包
    cd "$CENTOS_BUILD_DIR"
    tar -czf "../$CENTOS_PACKAGE_DIR/${PACKAGE_NAME}.tar.gz" "${PACKAGE_NAME}/"
    cd ..
    
    # 计算文件信息
    local file_size=$(du -h "$package_file" | cut -f1)
    local checksum=$(sha256sum "$package_file" | cut -d' ' -f1)
    
    log_success "打包完成: ${PACKAGE_NAME}.tar.gz ($file_size)"
    echo "$checksum  ${PACKAGE_NAME}.tar.gz" > "$CENTOS_PACKAGE_DIR/checksum.txt"
    
    echo "$package_file"
}

# 测试服务器连接
test_server_connection() {
    if [[ "$USE_MANUAL_DEPLOY" == "true" ]]; then
        log_info "手动部署模式，跳过自动连接测试"
        return 0
    fi

    log_info "测试服务器连接..."

    if sshpass -p "$SERVER_PASSWORD" ssh -o StrictHostKeyChecking=no -o ConnectTimeout=10 \
        "$SERVER_USER@$SERVER_IP" "echo 'Connection test successful'" &>/dev/null; then
        log_success "服务器连接测试成功"
    else
        log_error "无法连接到服务器 $SERVER_IP"
        log_error "请检查IP地址、用户名、密码和网络连接"
        exit 1
    fi
}

# 手动部署说明
show_manual_deploy_instructions() {
    local package_file=$1
    local package_filename=$(basename "$package_file")

    echo
    log_warning "=== 手动部署说明 ==="
    echo
    log_info "由于无法自动连接服务器，请按以下步骤手动部署："
    echo
    echo "1. 上传安装包到服务器:"
    echo "   scp $package_file root@$SERVER_IP:/tmp/"
    echo
    echo "2. 登录服务器:"
    echo "   ssh root@$SERVER_IP"
    echo
    echo "3. 在服务器上执行以下命令:"
    cat << 'EOF'
   cd /tmp
   tar -xzf kubelet-wuhrai-centos7.9-v2.0.0.tar.gz
   cd kubelet-wuhrai-centos7.9-v2.0.0

   # 备份旧版本 (如果存在)
   if [[ -f /usr/local/bin/kubelet-wuhrai ]]; then
       cp /usr/local/bin/kubelet-wuhrai /usr/local/bin/kubelet-wuhrai.backup.$(date +%Y%m%d_%H%M%S)
   fi

   # 安装新版本
   cp kubelet-wuhrai /usr/local/bin/
   chmod +x /usr/local/bin/kubelet-wuhrai

   # 创建配置目录
   mkdir -p /etc/kubelet-wuhrai
   [[ -d "./config" ]] && cp -r ./config/* /etc/kubelet-wuhrai/

   # 验证安装
   /usr/local/bin/kubelet-wuhrai --version

   # 清理临时文件
   cd /tmp
   rm -rf kubelet-wuhrai-centos7.9-v2.0.0*
EOF
    echo
    echo "4. 设置API密钥并测试:"
    echo "   export DEEPSEEK_API_KEY=\"your_api_key\""
    echo "   kubelet-wuhrai --query \"version\""
    echo
    log_success "手动部署说明已显示完成"
}

# 部署到服务器
deploy_to_server() {
    local package_file=$1

    if [[ "$USE_MANUAL_DEPLOY" == "true" ]]; then
        show_manual_deploy_instructions "$package_file"
        return 0
    fi

    log_deploy "开始部署到服务器 $SERVER_IP..."

    # 上传压缩包到服务器临时目录
    log_info "上传安装包到服务器..."
    if ! sshpass -p "$SERVER_PASSWORD" scp -o StrictHostKeyChecking=no \
        "$package_file" "$SERVER_USER@$SERVER_IP:/tmp/"; then
        log_error "上传安装包失败"
        exit 1
    fi
    
    local package_filename=$(basename "$package_file")
    
    # 在服务器上执行部署
    log_info "在服务器上执行部署..."
    sshpass -p "$SERVER_PASSWORD" ssh -o StrictHostKeyChecking=no \
        "$SERVER_USER@$SERVER_IP" << EOF
set -e

echo "开始在服务器上部署 kubelet-wuhrai..."

# 进入临时目录
cd /tmp

# 解压安装包
echo "解压安装包..."
tar -xzf "$package_filename"

# 进入解压目录
cd "${PACKAGE_NAME}"

# 备份旧版本 (如果存在)
if [[ -f "$SERVER_PATH/$PROJECT_NAME" ]]; then
    echo "备份旧版本..."
    cp "$SERVER_PATH/$PROJECT_NAME" "$SERVER_PATH/${PROJECT_NAME}.backup.\$(date +%Y%m%d_%H%M%S)"
fi

# 复制新版本到目标目录
echo "安装新版本到 $SERVER_PATH..."
cp "$PROJECT_NAME" "$SERVER_PATH/"
chmod +x "$SERVER_PATH/$PROJECT_NAME"

# 创建配置目录
mkdir -p /etc/kubelet-wuhrai
[[ -d "./config" ]] && cp -r ./config/* /etc/kubelet-wuhrai/

# 验证安装
echo "验证安装..."
$SERVER_PATH/$PROJECT_NAME --version

echo "部署完成！"
echo "二进制文件位置: $SERVER_PATH/$PROJECT_NAME"
echo "配置目录: /etc/kubelet-wuhrai/"

# 清理临时文件
cd /tmp
rm -rf "$package_filename" "${PACKAGE_NAME}"

echo "临时文件已清理"
EOF
    
    if [[ $? -eq 0 ]]; then
        log_success "部署完成！"
        log_info "服务器: $SERVER_IP"
        log_info "安装路径: $SERVER_PATH/$PROJECT_NAME"
        log_info "配置目录: /etc/kubelet-wuhrai/"
    else
        log_error "部署失败"
        exit 1
    fi
}

# 验证部署
verify_deployment() {
    if [[ "$USE_MANUAL_DEPLOY" == "true" ]]; then
        log_info "手动部署模式，请手动验证部署结果"
        return 0
    fi

    log_info "验证服务器部署..."

    log_info "检查二进制文件..."
    sshpass -p "$SERVER_PASSWORD" ssh -o StrictHostKeyChecking=no \
        "$SERVER_USER@$SERVER_IP" "ls -la $SERVER_PATH/$PROJECT_NAME"

    log_info "检查版本信息..."
    sshpass -p "$SERVER_PASSWORD" ssh -o StrictHostKeyChecking=no \
        "$SERVER_USER@$SERVER_IP" "$SERVER_PATH/$PROJECT_NAME --version"

    log_success "部署验证完成"
}

# 主函数
main() {
    echo "=================================================="
    echo "  kubelet-wuhrai CentOS 7.9 构建部署脚本"
    echo "=================================================="
    echo
    echo "目标服务器: $SERVER_IP"
    echo "部署路径: $SERVER_PATH"
    echo "版本: $VERSION"
    echo
    
    check_dependencies
    test_server_connection
    clean_build
    build_centos7
    
    local package_file=$(package_centos7)
    
    deploy_to_server "$package_file"
    verify_deployment
    
    echo
    log_success "🎉 CentOS 7.9 构建和部署任务全部完成！"
    echo
    log_info "服务器使用方法:"
    echo "  ssh root@$SERVER_IP"
    echo "  export DEEPSEEK_API_KEY=\"your_api_key\""
    echo "  $PROJECT_NAME --query \"version\""
    echo
    log_info "本地构建包位置: $package_file"
}

# 脚本入口
if [[ "${BASH_SOURCE[0]}" == "${0}" ]]; then
    main "$@"
fi
