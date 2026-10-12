#!/bin/bash

# kubelet-wuhrai 远程管理脚本
# 管理生产服务器上的kubelet-wuhrai服务

set -e

# 颜色输出
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m'

log_info() {
    echo -e "${BLUE}[INFO]${NC} $1"
}

log_success() {
    echo -e "${GREEN}[SUCCESS]${NC} $1"
}

log_error() {
    echo -e "${RED}[ERROR]${NC} $1"
}

# 配置变量
SERVER_HOST="${SERVER_HOST:-106.12.150.207}"
SERVER_USER="${SERVER_USER:-root}"
SSH_PORT="${SSH_PORT:-22}"
SERVICE_NAME="${SERVICE_NAME:-kubelet-wuhrai}"
SERVICE_PATH="${SERVICE_PATH:-/usr/local/bin}"
HEALTH_URL="${HEALTH_URL:-http://127.0.0.1:8888/api/health}"

ssh_remote() {
    ssh -p "${SSH_PORT}" "$@"
}

# 显示帮助信息
show_help() {
    echo "kubelet-wuhrai 远程管理脚本"
    echo ""
    echo "用法: $0 <命令>"
    echo ""
    echo "可用命令:"
    echo "  status      - 查看服务状态"
    echo "  start       - 启动服务"
    echo "  stop        - 停止服务"
    echo "  restart     - 重启服务"
    echo "  logs        - 查看实时日志"
    echo "  logs-tail   - 查看最近日志"
    echo "  health      - 健康检查"
    echo "  config      - 编辑配置文件"
    echo "  env         - 编辑环境变量"
    echo "  info        - 显示服务信息"
    echo "  shell       - 连接到服务器"
    echo ""
    echo "示例:"
    echo "  $0 status    # 查看服务状态"
    echo "  $0 logs      # 查看实时日志"
    echo "  $0 restart   # 重启服务"
    echo ""
}

# 检查服务器连接
check_connection() {
    if ! ssh_remote -o ConnectTimeout=5 -o BatchMode=yes "${SERVER_USER}@${SERVER_HOST}" true >/dev/null 2>&1; then
        log_error "无法连接到服务器 ${SERVER_USER}@${SERVER_HOST}"
        exit 1
    fi
}

# 查看服务状态
cmd_status() {
    log_info "查看服务状态..."
    ssh_remote "${SERVER_USER}@${SERVER_HOST}" "systemctl status ${SERVICE_NAME} --no-pager -l"
}

# 启动服务
cmd_start() {
    log_info "启动服务..."
    ssh_remote "${SERVER_USER}@${SERVER_HOST}" "systemctl start ${SERVICE_NAME}"
    log_success "服务启动命令已执行"
    sleep 2
    cmd_status
}

# 停止服务
cmd_stop() {
    log_info "停止服务..."
    ssh_remote "${SERVER_USER}@${SERVER_HOST}" "systemctl stop ${SERVICE_NAME}"
    log_success "服务停止命令已执行"
    sleep 2
    cmd_status
}

# 重启服务
cmd_restart() {
    log_info "重启服务..."
    ssh_remote "${SERVER_USER}@${SERVER_HOST}" "systemctl restart ${SERVICE_NAME}"
    log_success "服务重启命令已执行"
    sleep 3
    cmd_status
}

# 查看实时日志
cmd_logs() {
    log_info "查看实时日志 (Ctrl+C 退出)..."
    ssh_remote "${SERVER_USER}@${SERVER_HOST}" "journalctl -u ${SERVICE_NAME} -f"
}

# 查看最近日志
cmd_logs_tail() {
    log_info "查看最近50行日志..."
    ssh_remote "${SERVER_USER}@${SERVER_HOST}" "journalctl -u ${SERVICE_NAME} -n 50 --no-pager"
}

# 健康检查
cmd_health() {
    log_info "执行健康检查..."
    ssh_remote "${SERVER_USER}@${SERVER_HOST}" bash -s -- "${SERVICE_NAME}" "${HEALTH_URL}" << 'EOF'
        SERVICE_NAME="$1"
        HEALTH_URL="$2"
        echo "=== 服务状态 ==="
        systemctl is-active "${SERVICE_NAME}" || echo "服务未运行"
        
        echo ""
        echo "=== 端口监听 ==="
        if ss -tlnp | grep -E ':(8888|2081)[[:space:]]'; then
            echo "✅ 后端端口正在监听"
        else
            echo "❌ 未发现后端监听端口"
        fi

        echo ""
        echo "=== HTTP健康检查 ==="
        if curl --fail --silent --show-error "${HEALTH_URL}"; then
            echo ""
            echo "✅ HTTP健康检查通过"
        else
            echo "❌ HTTP健康检查失败"
        fi
        
        echo ""
        echo "=== 磁盘使用 ==="
        df -h /
        
        echo ""
        echo "=== 内存使用 ==="
        free -h
EOF
}

# 编辑配置文件
cmd_config() {
    log_info "编辑配置文件..."
    ssh_remote -t "${SERVER_USER}@${SERVER_HOST}" "systemctl cat ${SERVICE_NAME}"
}

# 编辑环境变量
cmd_env() {
    log_info "编辑环境变量文件..."
    ssh_remote -t "${SERVER_USER}@${SERVER_HOST}" "systemctl edit ${SERVICE_NAME}"
}

# 显示服务信息
cmd_info() {
    log_info "显示服务信息..."
    ssh_remote "${SERVER_USER}@${SERVER_HOST}" bash -s -- "${SERVICE_NAME}" "${SERVICE_PATH}" << 'EOF'
        SERVICE_NAME="$1"
        SERVICE_PATH="$2"
        echo "=== 服务基本信息 ==="
        echo "服务名称: ${SERVICE_NAME}"
        echo "安装路径: ${SERVICE_PATH}"
        systemctl show "${SERVICE_NAME}" -p FragmentPath -p ExecStart -p EnvironmentFiles
        
        echo ""
        echo "=== 文件列表 ==="
        ls -la "${SERVICE_PATH}/kubelet-wuhrai"
        
        echo ""
        echo "=== 二进制文件信息 ==="
        if [ -f "${SERVICE_PATH}/kubelet-wuhrai" ]; then
            file "${SERVICE_PATH}/kubelet-wuhrai"
            ls -lh "${SERVICE_PATH}/kubelet-wuhrai"
        fi
        
        echo ""
        echo "=== 系统信息 ==="
        uname -a
        cat /etc/redhat-release 2>/dev/null || cat /etc/os-release | head -2
EOF
}

# 连接到服务器
cmd_shell() {
    log_info "连接到服务器..."
    ssh_remote -t "${SERVER_USER}@${SERVER_HOST}"
}

# 主函数
main() {
    if [ $# -eq 0 ]; then
        show_help
        exit 1
    fi
    
    check_connection
    
    case "$1" in
        status)
            cmd_status
            ;;
        start)
            cmd_start
            ;;
        stop)
            cmd_stop
            ;;
        restart)
            cmd_restart
            ;;
        logs)
            cmd_logs
            ;;
        logs-tail)
            cmd_logs_tail
            ;;
        health)
            cmd_health
            ;;
        config)
            cmd_config
            ;;
        env)
            cmd_env
            ;;
        info)
            cmd_info
            ;;
        shell)
            cmd_shell
            ;;
        help|--help|-h)
            show_help
            ;;
        *)
            log_error "未知命令: $1"
            echo ""
            show_help
            exit 1
            ;;
    esac
}

# 运行主函数
main "$@"
