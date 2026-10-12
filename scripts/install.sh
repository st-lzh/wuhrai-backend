#!/bin/bash

# kubelet-wuhrai HTTP服务器安装脚本
# 用于在主机上安装和配置kubelet-wuhrai HTTP服务

set -e

# 颜色定义
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m' # No Color

# 配置变量
INSTALL_DIR="/opt/kubelet-wuhrai"
SERVICE_NAME="kubelet-wuhrai-http"
SERVICE_USER="kubelet-wuhrai"
HTTP_PORT="2081"
LOG_LEVEL="2"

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

# 检查是否为root用户
check_root() {
    if [[ $EUID -ne 0 ]]; then
        log_error "此脚本需要root权限运行"
        log_info "请使用: sudo $0"
        exit 1
    fi
}

# 检查系统要求
check_system() {
    log_info "检查系统要求..."
    
    # 检查操作系统
    if [[ ! -f /etc/os-release ]]; then
        log_error "不支持的操作系统"
        exit 1
    fi
    
    source /etc/os-release
    log_info "检测到操作系统: $PRETTY_NAME"
    
    # 检查架构
    ARCH=$(uname -m)
    log_info "系统架构: $ARCH"
    
    if [[ "$ARCH" != "x86_64" && "$ARCH" != "aarch64" ]]; then
        log_warning "未测试的系统架构: $ARCH"
    fi
    
    # 检查必要命令
    local required_commands=("curl" "systemctl" "useradd")
    for cmd in "${required_commands[@]}"; do
        if ! command -v "$cmd" &> /dev/null; then
            log_error "缺少必要命令: $cmd"
            exit 1
        fi
    done
    
    log_success "系统检查通过"
}

# 创建服务用户
create_user() {
    log_info "创建服务用户: $SERVICE_USER"
    
    if id "$SERVICE_USER" &>/dev/null; then
        log_info "用户 $SERVICE_USER 已存在"
    else
        useradd --system --shell /bin/false --home-dir "$INSTALL_DIR" --create-home "$SERVICE_USER"
        log_success "用户 $SERVICE_USER 创建成功"
    fi
}

# 创建安装目录
create_directories() {
    log_info "创建安装目录..."
    
    mkdir -p "$INSTALL_DIR"/{bin,config,logs,data}
    chown -R "$SERVICE_USER:$SERVICE_USER" "$INSTALL_DIR"
    chmod 755 "$INSTALL_DIR"
    
    log_success "目录创建完成"
}

# 安装二进制文件
install_binary() {
    log_info "安装kubelet-wuhrai二进制文件..."
    
    # 检查当前目录是否有编译好的二进制文件
    if [[ -f "./kubelet-wuhrai-http" ]]; then
        log_info "发现本地二进制文件，正在安装..."
        cp "./kubelet-wuhrai-http" "$INSTALL_DIR/bin/"
        chmod +x "$INSTALL_DIR/bin/kubelet-wuhrai-http"
        chown "$SERVICE_USER:$SERVICE_USER" "$INSTALL_DIR/bin/kubelet-wuhrai-http"
    else
        log_info "本地未找到二进制文件，需要先编译"
        log_info "请运行: go build -o kubelet-wuhrai-http ./cmd/"
        exit 1
    fi
    
    # 创建符号链接到系统PATH
    ln -sf "$INSTALL_DIR/bin/kubelet-wuhrai-http" "/usr/local/bin/kubelet-wuhrai-http"
    
    log_success "二进制文件安装完成"
}

# 创建配置文件
create_config() {
    log_info "创建配置文件..."
    
    cat > "$INSTALL_DIR/config/config.yaml" << EOF
# kubelet-wuhrai HTTP服务器配置文件
http:
  port: $HTTP_PORT
  host: "0.0.0.0"
  timeout: 300s
  cors:
    enabled: true
    origins: ["*"]
    methods: ["GET", "POST", "OPTIONS"]
    headers: ["Content-Type", "Authorization", "X-Requested-With"]

logging:
  level: $LOG_LEVEL
  format: "json"
  output: "$INSTALL_DIR/logs/kubelet-wuhrai.log"

agent:
  max_iterations: 20
  streaming_output: true
  skip_permissions: false

# AI提供商配置（通过环境变量设置）
# DEEPSEEK_API_KEY=your_deepseek_api_key
# OPENAI_API_KEY=your_openai_api_key
# OPENAI_BASE_URL=https://api.openai.com/v1
# QWEN_API_KEY=your_qwen_api_key
# GEMINI_API_KEY=your_gemini_api_key
EOF

    chown "$SERVICE_USER:$SERVICE_USER" "$INSTALL_DIR/config/config.yaml"
    chmod 644 "$INSTALL_DIR/config/config.yaml"
    
    log_success "配置文件创建完成"
}

# 创建systemd服务文件
create_service() {
    log_info "创建systemd服务文件..."
    
    cat > "/etc/systemd/system/$SERVICE_NAME.service" << EOF
[Unit]
Description=kubelet-wuhrai HTTP Server
Documentation=https://github.com/st-lzh/kubelet-wuhrai
After=network.target
Wants=network.target

[Service]
Type=simple
User=$SERVICE_USER
Group=$SERVICE_USER
WorkingDirectory=$INSTALL_DIR
ExecStart=$INSTALL_DIR/bin/kubelet-wuhrai-http --http-server --http-port $HTTP_PORT -v=$LOG_LEVEL
ExecReload=/bin/kill -HUP \$MAINPID
Restart=always
RestartSec=5
StandardOutput=journal
StandardError=journal
SyslogIdentifier=$SERVICE_NAME

# 环境变量文件
EnvironmentFile=-$INSTALL_DIR/config/environment

# 安全设置
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true
ReadWritePaths=$INSTALL_DIR/logs $INSTALL_DIR/data
CapabilityBoundingSet=CAP_NET_BIND_SERVICE

# 资源限制
LimitNOFILE=65536
LimitNPROC=4096

[Install]
WantedBy=multi-user.target
EOF

    systemctl daemon-reload
    log_success "systemd服务文件创建完成"
}

# 创建环境变量文件模板
create_env_template() {
    log_info "创建环境变量配置模板..."
    
    cat > "$INSTALL_DIR/config/environment.template" << EOF
# kubelet-wuhrai HTTP服务器环境变量配置
# 复制此文件为 environment 并填入实际的API密钥

# DeepSeek配置
#DEEPSEEK_API_KEY=your_deepseek_api_key_here

# OpenAI配置
#OPENAI_API_KEY=your_openai_api_key_here
#OPENAI_BASE_URL=https://api.openai.com/v1

# 通义千问配置
#QWEN_API_KEY=your_qwen_api_key_here

# Gemini配置
#GEMINI_API_KEY=your_gemini_api_key_here

# Kubernetes配置
#KUBECONFIG=/home/$SERVICE_USER/.kube/config

# 其他配置
#LOG_LEVEL=2
#HTTP_PORT=2081
EOF

    chown "$SERVICE_USER:$SERVICE_USER" "$INSTALL_DIR/config/environment.template"
    chmod 644 "$INSTALL_DIR/config/environment.template"
    
    log_success "环境变量模板创建完成"
}

# 创建管理脚本
create_management_scripts() {
    log_info "创建管理脚本..."
    
    # 创建启动脚本
    cat > "$INSTALL_DIR/bin/start.sh" << EOF
#!/bin/bash
systemctl start $SERVICE_NAME
systemctl status $SERVICE_NAME
EOF

    # 创建停止脚本
    cat > "$INSTALL_DIR/bin/stop.sh" << EOF
#!/bin/bash
systemctl stop $SERVICE_NAME
EOF

    # 创建重启脚本
    cat > "$INSTALL_DIR/bin/restart.sh" << EOF
#!/bin/bash
systemctl restart $SERVICE_NAME
systemctl status $SERVICE_NAME
EOF

    # 创建状态检查脚本
    cat > "$INSTALL_DIR/bin/status.sh" << EOF
#!/bin/bash
systemctl status $SERVICE_NAME
echo ""
echo "服务端口检查:"
netstat -tlnp | grep :$HTTP_PORT || echo "端口 $HTTP_PORT 未监听"
echo ""
echo "最近日志:"
journalctl -u $SERVICE_NAME --no-pager -n 10
EOF

    chmod +x "$INSTALL_DIR/bin"/*.sh
    chown "$SERVICE_USER:$SERVICE_USER" "$INSTALL_DIR/bin"/*.sh
    
    log_success "管理脚本创建完成"
}

# 设置防火墙规则
setup_firewall() {
    log_info "配置防火墙规则..."
    
    if command -v ufw &> /dev/null; then
        ufw allow $HTTP_PORT/tcp
        log_success "UFW防火墙规则已添加"
    elif command -v firewall-cmd &> /dev/null; then
        firewall-cmd --permanent --add-port=$HTTP_PORT/tcp
        firewall-cmd --reload
        log_success "firewalld防火墙规则已添加"
    else
        log_warning "未检测到防火墙管理工具，请手动开放端口 $HTTP_PORT"
    fi
}

# 主安装流程
main() {
    log_info "开始安装kubelet-wuhrai HTTP服务器..."
    
    check_root
    check_system
    create_user
    create_directories
    install_binary
    create_config
    create_service
    create_env_template
    create_management_scripts
    setup_firewall
    
    log_success "安装完成！"
    echo ""
    log_info "下一步操作："
    log_info "1. 配置API密钥: cp $INSTALL_DIR/config/environment.template $INSTALL_DIR/config/environment"
    log_info "2. 编辑环境变量: nano $INSTALL_DIR/config/environment"
    log_info "3. 启动服务: systemctl enable --now $SERVICE_NAME"
    log_info "4. 检查状态: $INSTALL_DIR/bin/status.sh"
    log_info "5. 测试API: curl http://localhost:$HTTP_PORT/api/health"
    echo ""
    log_info "服务管理命令："
    log_info "- 启动: systemctl start $SERVICE_NAME"
    log_info "- 停止: systemctl stop $SERVICE_NAME"
    log_info "- 重启: systemctl restart $SERVICE_NAME"
    log_info "- 状态: systemctl status $SERVICE_NAME"
    log_info "- 日志: journalctl -u $SERVICE_NAME -f"
}

# 执行主函数
main "$@"
