#!/bin/bash

# kubelet-wuhrai HTTP服务器管理脚本
# 提供服务的启动、停止、重启、状态检查等功能

set -e

# 设置脚本权限
chmod +x "$0" 2>/dev/null || true

# 颜色定义
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m' # No Color

# 配置变量
SERVICE_NAME="kubelet-wuhrai-http"
INSTALL_DIR="/opt/kubelet-wuhrai"
HTTP_PORT="2081"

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

# 显示帮助信息
show_help() {
    echo "kubelet-wuhrai HTTP服务器管理脚本"
    echo ""
    echo "用法: $0 <命令> [选项]"
    echo ""
    echo "命令:"
    echo "  start       启动服务"
    echo "  stop        停止服务"
    echo "  restart     重启服务"
    echo "  status      显示服务状态"
    echo "  logs        显示服务日志"
    echo "  health      检查服务健康状态"
    echo "  config      显示配置信息"
    echo "  test        测试API连接"
    echo "  enable      启用开机自启"
    echo "  disable     禁用开机自启"
    echo "  reload      重新加载配置"
    echo ""
    echo "选项:"
    echo "  -f, --follow    跟踪日志输出 (用于logs命令)"
    echo "  -n, --lines N   显示最后N行日志 (默认50)"
    echo "  -h, --help      显示此帮助信息"
    echo ""
    echo "示例:"
    echo "  $0 start                启动服务"
    echo "  $0 logs -f              跟踪日志输出"
    echo "  $0 logs -n 100          显示最后100行日志"
    echo "  $0 test                 测试API连接"
}

# 检查服务是否存在
check_service_exists() {
    if ! systemctl list-unit-files | grep -q "$SERVICE_NAME.service"; then
        log_error "服务 $SERVICE_NAME 不存在"
        log_info "请先运行安装脚本进行安装"
        exit 1
    fi
}

# 启动服务
start_service() {
    log_info "启动服务 $SERVICE_NAME..."
    
    if systemctl is-active --quiet "$SERVICE_NAME"; then
        log_warning "服务已经在运行"
        return 0
    fi
    
    systemctl start "$SERVICE_NAME"
    sleep 2
    
    if systemctl is-active --quiet "$SERVICE_NAME"; then
        log_success "服务启动成功"
        show_service_status
    else
        log_error "服务启动失败"
        log_info "查看详细日志: journalctl -u $SERVICE_NAME -n 20"
        exit 1
    fi
}

# 停止服务
stop_service() {
    log_info "停止服务 $SERVICE_NAME..."
    
    if ! systemctl is-active --quiet "$SERVICE_NAME"; then
        log_warning "服务未运行"
        return 0
    fi
    
    systemctl stop "$SERVICE_NAME"
    sleep 2
    
    if ! systemctl is-active --quiet "$SERVICE_NAME"; then
        log_success "服务停止成功"
    else
        log_error "服务停止失败"
        exit 1
    fi
}

# 重启服务
restart_service() {
    log_info "重启服务 $SERVICE_NAME..."
    
    systemctl restart "$SERVICE_NAME"
    sleep 2
    
    if systemctl is-active --quiet "$SERVICE_NAME"; then
        log_success "服务重启成功"
        show_service_status
    else
        log_error "服务重启失败"
        log_info "查看详细日志: journalctl -u $SERVICE_NAME -n 20"
        exit 1
    fi
}

# 显示服务状态
show_service_status() {
    log_info "服务状态信息:"
    echo ""
    
    # systemd状态
    systemctl status "$SERVICE_NAME" --no-pager -l
    
    echo ""
    log_info "网络端口状态:"
    if netstat -tlnp 2>/dev/null | grep ":$HTTP_PORT "; then
        log_success "端口 $HTTP_PORT 正在监听"
    else
        log_warning "端口 $HTTP_PORT 未监听"
    fi
    
    echo ""
    log_info "进程信息:"
    ps aux | grep kubelet-wuhrai-http | grep -v grep || log_warning "未找到相关进程"
}

# 显示服务日志
show_logs() {
    local follow=false
    local lines=50
    
    # 解析参数
    while [[ $# -gt 0 ]]; do
        case $1 in
            -f|--follow)
                follow=true
                shift
                ;;
            -n|--lines)
                lines="$2"
                shift 2
                ;;
            *)
                shift
                ;;
        esac
    done
    
    log_info "显示服务日志 (最后 $lines 行)..."
    echo ""
    
    if $follow; then
        journalctl -u "$SERVICE_NAME" -n "$lines" -f
    else
        journalctl -u "$SERVICE_NAME" -n "$lines" --no-pager
    fi
}

# 健康检查
health_check() {
    log_info "执行健康检查..."
    
    # 检查服务状态
    if ! systemctl is-active --quiet "$SERVICE_NAME"; then
        log_error "服务未运行"
        return 1
    fi
    
    # 检查端口
    if ! netstat -tlnp 2>/dev/null | grep -q ":$HTTP_PORT "; then
        log_error "端口 $HTTP_PORT 未监听"
        return 1
    fi
    
    # 检查API响应
    local health_url="http://localhost:$HTTP_PORT/api/health"
    if command -v curl &> /dev/null; then
        log_info "测试API端点: $health_url"
        
        local response
        if response=$(curl -s -f "$health_url" 2>/dev/null); then
            log_success "API健康检查通过"
            echo "响应: $response"
            return 0
        else
            log_error "API健康检查失败"
            return 1
        fi
    else
        log_warning "curl命令不可用，跳过API测试"
    fi
    
    log_success "基础健康检查通过"
}

# 显示配置信息
show_config() {
    log_info "配置信息:"
    echo ""
    
    echo "安装目录: $INSTALL_DIR"
    echo "服务名称: $SERVICE_NAME"
    echo "HTTP端口: $HTTP_PORT"
    echo ""
    
    if [[ -f "$INSTALL_DIR/config/config.yaml" ]]; then
        log_info "配置文件内容:"
        cat "$INSTALL_DIR/config/config.yaml"
    else
        log_warning "配置文件不存在: $INSTALL_DIR/config/config.yaml"
    fi
    
    echo ""
    if [[ -f "$INSTALL_DIR/config/environment" ]]; then
        log_info "环境变量配置:"
        grep -v '^#' "$INSTALL_DIR/config/environment" | grep -v '^$' || log_info "环境变量文件为空"
    else
        log_warning "环境变量文件不存在: $INSTALL_DIR/config/environment"
    fi
}

# 测试API连接
test_api() {
    log_info "测试API连接..."
    
    if ! command -v curl &> /dev/null; then
        log_error "curl命令不可用"
        exit 1
    fi
    
    local base_url="http://localhost:$HTTP_PORT"
    
    # 测试健康检查端点
    log_info "测试健康检查端点..."
    if curl -s -f "$base_url/api/health" > /dev/null; then
        log_success "健康检查端点正常"
    else
        log_error "健康检查端点失败"
    fi
    
    # 测试版本信息端点
    log_info "测试版本信息端点..."
    if curl -s -f "$base_url/api/version" > /dev/null; then
        log_success "版本信息端点正常"
    else
        log_error "版本信息端点失败"
    fi
    
    # 显示详细响应
    echo ""
    log_info "API响应详情:"
    echo "健康检查:"
    curl -s "$base_url/api/health" | jq . 2>/dev/null || curl -s "$base_url/api/health"
    echo ""
    echo "版本信息:"
    curl -s "$base_url/api/version" | jq . 2>/dev/null || curl -s "$base_url/api/version"
}

# 启用开机自启
enable_service() {
    log_info "启用开机自启..."
    
    systemctl enable "$SERVICE_NAME"
    log_success "开机自启已启用"
}

# 禁用开机自启
disable_service() {
    log_info "禁用开机自启..."
    
    systemctl disable "$SERVICE_NAME"
    log_success "开机自启已禁用"
}

# 重新加载配置
reload_config() {
    log_info "重新加载配置..."
    
    systemctl reload "$SERVICE_NAME" 2>/dev/null || {
        log_warning "服务不支持reload，将执行restart"
        restart_service
        return
    }
    
    log_success "配置重新加载完成"
}

# 主函数
main() {
    local command="$1"
    shift || true
    
    case "$command" in
        start)
            check_service_exists
            start_service
            ;;
        stop)
            check_service_exists
            stop_service
            ;;
        restart)
            check_service_exists
            restart_service
            ;;
        status)
            check_service_exists
            show_service_status
            ;;
        logs)
            check_service_exists
            show_logs "$@"
            ;;
        health)
            check_service_exists
            health_check
            ;;
        config)
            show_config
            ;;
        test)
            test_api
            ;;
        enable)
            check_service_exists
            enable_service
            ;;
        disable)
            check_service_exists
            disable_service
            ;;
        reload)
            check_service_exists
            reload_config
            ;;
        -h|--help|help)
            show_help
            ;;
        "")
            log_error "缺少命令参数"
            echo ""
            show_help
            exit 1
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
