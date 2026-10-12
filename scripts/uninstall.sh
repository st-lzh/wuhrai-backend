#!/bin/bash

# kubelet-wuhrai HTTP服务器卸载脚本
# 用于完全卸载kubelet-wuhrai HTTP服务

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

# 确认卸载
confirm_uninstall() {
    echo ""
    log_warning "这将完全卸载kubelet-wuhrai HTTP服务器，包括："
    echo "  - 停止并删除systemd服务"
    echo "  - 删除安装目录: $INSTALL_DIR"
    echo "  - 删除服务用户: $SERVICE_USER"
    echo "  - 删除符号链接"
    echo ""
    
    read -p "确定要继续吗？(y/N): " -n 1 -r
    echo ""
    
    if [[ ! $REPLY =~ ^[Yy]$ ]]; then
        log_info "取消卸载"
        exit 0
    fi
}

# 停止并禁用服务
stop_service() {
    log_info "停止并禁用服务..."
    
    if systemctl is-active --quiet "$SERVICE_NAME"; then
        systemctl stop "$SERVICE_NAME"
        log_success "服务已停止"
    else
        log_info "服务未运行"
    fi
    
    if systemctl is-enabled --quiet "$SERVICE_NAME" 2>/dev/null; then
        systemctl disable "$SERVICE_NAME"
        log_success "服务已禁用"
    else
        log_info "服务未启用"
    fi
}

# 删除systemd服务文件
remove_service_file() {
    log_info "删除systemd服务文件..."
    
    if [[ -f "/etc/systemd/system/$SERVICE_NAME.service" ]]; then
        rm -f "/etc/systemd/system/$SERVICE_NAME.service"
        systemctl daemon-reload
        log_success "服务文件已删除"
    else
        log_info "服务文件不存在"
    fi
}

# 删除符号链接
remove_symlinks() {
    log_info "删除符号链接..."
    
    local links=(
        "/usr/local/bin/kubelet-wuhrai-http"
        "/usr/bin/kubelet-wuhrai-http"
    )
    
    for link in "${links[@]}"; do
        if [[ -L "$link" ]]; then
            rm -f "$link"
            log_success "已删除符号链接: $link"
        fi
    done
}

# 备份配置文件
backup_config() {
    log_info "备份配置文件..."
    
    if [[ -d "$INSTALL_DIR/config" ]]; then
        local backup_dir="/tmp/kubelet-wuhrai-backup-$(date +%Y%m%d_%H%M%S)"
        mkdir -p "$backup_dir"
        
        cp -r "$INSTALL_DIR/config" "$backup_dir/"
        cp -r "$INSTALL_DIR/logs" "$backup_dir/" 2>/dev/null || true
        
        log_success "配置文件已备份到: $backup_dir"
        log_info "如需恢复，请手动复制配置文件"
    fi
}

# 删除安装目录
remove_install_dir() {
    log_info "删除安装目录..."
    
    if [[ -d "$INSTALL_DIR" ]]; then
        rm -rf "$INSTALL_DIR"
        log_success "安装目录已删除: $INSTALL_DIR"
    else
        log_info "安装目录不存在"
    fi
}

# 删除服务用户
remove_user() {
    log_info "删除服务用户..."
    
    if id "$SERVICE_USER" &>/dev/null; then
        # 停止用户的所有进程
        pkill -u "$SERVICE_USER" 2>/dev/null || true
        sleep 2
        
        # 删除用户
        userdel "$SERVICE_USER" 2>/dev/null || true
        log_success "服务用户已删除: $SERVICE_USER"
    else
        log_info "服务用户不存在"
    fi
}

# 清理防火墙规则
cleanup_firewall() {
    log_info "清理防火墙规则..."
    
    local http_port="2081"
    
    if command -v ufw &> /dev/null; then
        ufw delete allow $http_port/tcp 2>/dev/null || true
        log_success "UFW防火墙规则已删除"
    elif command -v firewall-cmd &> /dev/null; then
        firewall-cmd --permanent --remove-port=$http_port/tcp 2>/dev/null || true
        firewall-cmd --reload 2>/dev/null || true
        log_success "firewalld防火墙规则已删除"
    else
        log_info "未检测到防火墙管理工具"
    fi
}

# 清理日志
cleanup_logs() {
    log_info "清理系统日志..."
    
    # 清理journalctl日志
    journalctl --vacuum-time=1d --quiet 2>/dev/null || true
    
    log_success "系统日志已清理"
}

# 验证卸载
verify_uninstall() {
    log_info "验证卸载结果..."
    
    local issues=()
    
    # 检查服务状态
    if systemctl list-units --all | grep -q "$SERVICE_NAME"; then
        issues+=("systemd服务仍然存在")
    fi
    
    # 检查安装目录
    if [[ -d "$INSTALL_DIR" ]]; then
        issues+=("安装目录仍然存在: $INSTALL_DIR")
    fi
    
    # 检查用户
    if id "$SERVICE_USER" &>/dev/null; then
        issues+=("服务用户仍然存在: $SERVICE_USER")
    fi
    
    # 检查符号链接
    if [[ -L "/usr/local/bin/kubelet-wuhrai-http" ]]; then
        issues+=("符号链接仍然存在")
    fi
    
    # 检查端口占用
    if netstat -tlnp 2>/dev/null | grep -q ":2081 "; then
        issues+=("端口2081仍被占用")
    fi
    
    if [[ ${#issues[@]} -eq 0 ]]; then
        log_success "卸载验证通过，所有组件已清理"
    else
        log_warning "发现以下问题："
        for issue in "${issues[@]}"; do
            echo "  - $issue"
        done
        log_info "请手动检查并清理剩余组件"
    fi
}

# 主卸载流程
main() {
    log_info "开始卸载kubelet-wuhrai HTTP服务器..."
    
    check_root
    confirm_uninstall
    
    backup_config
    stop_service
    remove_service_file
    remove_symlinks
    remove_install_dir
    remove_user
    cleanup_firewall
    cleanup_logs
    verify_uninstall
    
    log_success "卸载完成！"
    echo ""
    log_info "如果需要重新安装，请运行安装脚本"
    log_info "配置文件备份位置请查看上面的日志信息"
}

# 执行主函数
main "$@"
