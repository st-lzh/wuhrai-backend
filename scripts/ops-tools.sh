#!/bin/bash

# kubelet-wuhrai HTTP服务器运维工具脚本
# 提供日常运维操作的便捷工具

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
BASE_URL="http://localhost:2081"
INSTALL_DIR="/opt/kubelet-wuhrai"
LOG_DIR="/opt/kubelet-wuhrai/logs"
CONFIG_DIR="/opt/kubelet-wuhrai/config"
BACKUP_DIR="/backup/kubelet-wuhrai"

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
    echo "kubelet-wuhrai HTTP服务器运维工具"
    echo ""
    echo "用法: $0 [命令] [选项]"
    echo ""
    echo "服务管理:"
    echo "  start           启动服务"
    echo "  stop            停止服务"
    echo "  restart         重启服务"
    echo "  status          显示服务状态"
    echo "  reload          重新加载配置"
    echo ""
    echo "日志管理:"
    echo "  logs            显示日志"
    echo "  logs-follow     跟踪日志"
    echo "  logs-error      显示错误日志"
    echo "  logs-clean      清理旧日志"
    echo "  logs-rotate     手动轮转日志"
    echo ""
    echo "配置管理:"
    echo "  config-show     显示配置"
    echo "  config-edit     编辑配置"
    echo "  config-backup   备份配置"
    echo "  config-restore  恢复配置"
    echo "  config-validate 验证配置"
    echo ""
    echo "系统诊断:"
    echo "  diagnose        系统诊断"
    echo "  health          健康检查"
    echo "  performance     性能检查"
    echo "  network         网络检查"
    echo "  dependencies    依赖检查"
    echo ""
    echo "维护操作:"
    echo "  backup          创建备份"
    echo "  restore         恢复备份"
    echo "  update          更新服务"
    echo "  cleanup         清理系统"
    echo "  reset           重置服务"
    echo ""
    echo "选项:"
    echo "  -f, --follow    跟踪输出 (用于logs命令)"
    echo "  -n, --lines N   显示最后N行 (默认50)"
    echo "  --backup-name   指定备份名称"
    echo "  -h, --help      显示此帮助信息"
}

# 服务管理函数
service_start() {
    log_info "启动服务..."
    sudo systemctl start "$SERVICE_NAME"
    sleep 2
    if systemctl is-active --quiet "$SERVICE_NAME"; then
        log_success "服务启动成功"
    else
        log_error "服务启动失败"
        return 1
    fi
}

service_stop() {
    log_info "停止服务..."
    sudo systemctl stop "$SERVICE_NAME"
    sleep 2
    if ! systemctl is-active --quiet "$SERVICE_NAME"; then
        log_success "服务停止成功"
    else
        log_error "服务停止失败"
        return 1
    fi
}

service_restart() {
    log_info "重启服务..."
    sudo systemctl restart "$SERVICE_NAME"
    sleep 2
    if systemctl is-active --quiet "$SERVICE_NAME"; then
        log_success "服务重启成功"
    else
        log_error "服务重启失败"
        return 1
    fi
}

service_status() {
    log_info "服务状态:"
    systemctl status "$SERVICE_NAME" --no-pager -l
    
    echo ""
    log_info "端口状态:"
    netstat -tlnp 2>/dev/null | grep ":2081 " || log_warning "端口2081未监听"
    
    echo ""
    log_info "进程信息:"
    ps aux | grep kubelet-wuhrai-http | grep -v grep || log_warning "未找到相关进程"
}

service_reload() {
    log_info "重新加载配置..."
    sudo systemctl reload "$SERVICE_NAME" 2>/dev/null || {
        log_warning "服务不支持reload，执行restart"
        service_restart
    }
}

# 日志管理函数
logs_show() {
    local lines="${1:-50}"
    log_info "显示最后 $lines 行日志:"
    sudo journalctl -u "$SERVICE_NAME" -n "$lines" --no-pager
}

logs_follow() {
    log_info "跟踪日志输出 (按Ctrl+C退出):"
    sudo journalctl -u "$SERVICE_NAME" -f
}

logs_error() {
    local lines="${1:-50}"
    log_info "显示最后 $lines 行错误日志:"
    sudo journalctl -u "$SERVICE_NAME" -n "$lines" --no-pager | grep -i error || log_info "未找到错误日志"
}

logs_clean() {
    log_info "清理旧日志..."
    
    # 清理systemd日志
    sudo journalctl --vacuum-time=7d
    
    # 清理应用日志
    if [[ -d "$LOG_DIR" ]]; then
        find "$LOG_DIR" -name "*.log" -mtime +7 -delete
        log_success "应用日志清理完成"
    fi
    
    log_success "日志清理完成"
}

logs_rotate() {
    log_info "手动轮转日志..."
    sudo logrotate -f /etc/logrotate.d/kubelet-wuhrai 2>/dev/null || {
        log_warning "logrotate配置不存在，跳过"
    }
    log_success "日志轮转完成"
}

# 配置管理函数
config_show() {
    log_info "当前配置:"
    echo ""
    
    if [[ -f "$CONFIG_DIR/config.yaml" ]]; then
        echo "=== 主配置文件 ==="
        cat "$CONFIG_DIR/config.yaml"
        echo ""
    fi
    
    if [[ -f "$CONFIG_DIR/environment" ]]; then
        echo "=== 环境变量配置 ==="
        grep -v '^#' "$CONFIG_DIR/environment" | grep -v '^$' || echo "环境变量文件为空"
        echo ""
    fi
    
    echo "=== systemd服务配置 ==="
    systemctl cat "$SERVICE_NAME" 2>/dev/null || log_warning "服务配置不存在"
}

config_edit() {
    local config_type="${1:-main}"
    
    case "$config_type" in
        main|config)
            log_info "编辑主配置文件..."
            sudo "${EDITOR:-nano}" "$CONFIG_DIR/config.yaml"
            ;;
        env|environment)
            log_info "编辑环境变量配置..."
            sudo "${EDITOR:-nano}" "$CONFIG_DIR/environment"
            ;;
        service)
            log_info "编辑systemd服务配置..."
            sudo systemctl edit "$SERVICE_NAME"
            ;;
        *)
            log_error "未知配置类型: $config_type"
            log_info "可用类型: main, env, service"
            return 1
            ;;
    esac
    
    log_info "配置编辑完成，建议重启服务使配置生效"
}

config_backup() {
    local backup_name="${1:-config-$(date +%Y%m%d_%H%M%S)}"
    local backup_path="$BACKUP_DIR/$backup_name"
    
    log_info "备份配置到: $backup_path"
    
    sudo mkdir -p "$backup_path"
    sudo cp -r "$CONFIG_DIR" "$backup_path/"
    sudo systemctl cat "$SERVICE_NAME" > "$backup_path/service-config.txt" 2>/dev/null || true
    
    log_success "配置备份完成"
}

config_restore() {
    local backup_name="$1"
    
    if [[ -z "$backup_name" ]]; then
        log_error "请指定备份名称"
        log_info "可用备份:"
        ls -la "$BACKUP_DIR" 2>/dev/null || log_warning "未找到备份目录"
        return 1
    fi
    
    local backup_path="$BACKUP_DIR/$backup_name"
    
    if [[ ! -d "$backup_path" ]]; then
        log_error "备份不存在: $backup_path"
        return 1
    fi
    
    log_info "从备份恢复配置: $backup_name"
    
    # 备份当前配置
    config_backup "pre-restore-$(date +%Y%m%d_%H%M%S)"
    
    # 恢复配置
    sudo cp -r "$backup_path/config"/* "$CONFIG_DIR/"
    
    log_success "配置恢复完成，建议重启服务"
}

config_validate() {
    log_info "验证配置文件..."
    
    local errors=0
    
    # 检查主配置文件
    if [[ -f "$CONFIG_DIR/config.yaml" ]]; then
        if command -v yamllint &> /dev/null; then
            yamllint "$CONFIG_DIR/config.yaml" || errors=$((errors + 1))
        else
            log_warning "yamllint未安装，跳过YAML语法检查"
        fi
    else
        log_error "主配置文件不存在"
        errors=$((errors + 1))
    fi
    
    # 检查环境变量文件
    if [[ -f "$CONFIG_DIR/environment" ]]; then
        # 简单检查环境变量格式
        if grep -q "^[A-Z_][A-Z0-9_]*=" "$CONFIG_DIR/environment"; then
            log_success "环境变量文件格式正确"
        else
            log_warning "环境变量文件可能格式不正确"
        fi
    else
        log_warning "环境变量文件不存在"
    fi
    
    # 检查服务配置
    if systemctl cat "$SERVICE_NAME" &> /dev/null; then
        log_success "systemd服务配置存在"
    else
        log_error "systemd服务配置不存在"
        errors=$((errors + 1))
    fi
    
    if [[ $errors -eq 0 ]]; then
        log_success "配置验证通过"
    else
        log_error "配置验证失败，发现 $errors 个错误"
        return 1
    fi
}

# 系统诊断函数
diagnose_system() {
    log_info "执行系统诊断..."
    
    echo "=== 系统诊断报告 ==="
    echo "生成时间: $(date)"
    echo ""
    
    # 服务状态
    echo "1. 服务状态:"
    if systemctl is-active --quiet "$SERVICE_NAME"; then
        echo "   ✅ 服务运行正常"
    else
        echo "   ❌ 服务未运行"
    fi
    
    # API连接
    echo ""
    echo "2. API连接:"
    if curl -s -f "$BASE_URL/api/health" > /dev/null; then
        echo "   ✅ API连接正常"
    else
        echo "   ❌ API连接失败"
    fi
    
    # 端口监听
    echo ""
    echo "3. 端口监听:"
    if netstat -tlnp 2>/dev/null | grep -q ":2081 "; then
        echo "   ✅ 端口2081正在监听"
    else
        echo "   ❌ 端口2081未监听"
    fi
    
    # 磁盘空间
    echo ""
    echo "4. 磁盘空间:"
    local disk_usage=$(df "$INSTALL_DIR" | tail -1 | awk '{print $5}' | sed 's/%//')
    if [[ $disk_usage -lt 80 ]]; then
        echo "   ✅ 磁盘空间充足 (${disk_usage}%)"
    else
        echo "   ⚠️  磁盘空间不足 (${disk_usage}%)"
    fi
    
    # 内存使用
    echo ""
    echo "5. 内存使用:"
    local memory_usage=$(free | grep Mem | awk '{printf "%.1f", $3/$2 * 100.0}')
    echo "   📊 系统内存使用率: ${memory_usage}%"
    
    # 进程状态
    echo ""
    echo "6. 进程状态:"
    local pid=$(pgrep -f kubelet-wuhrai-http | head -1)
    if [[ -n "$pid" ]]; then
        echo "   ✅ 进程运行正常 (PID: $pid)"
        local process_memory=$(ps -p "$pid" -o rss --no-headers 2>/dev/null | awk '{print $1/1024}')
        echo "   📊 进程内存使用: ${process_memory}MB"
    else
        echo "   ❌ 未找到进程"
    fi
    
    # 日志错误
    echo ""
    echo "7. 最近错误:"
    local error_count=$(sudo journalctl -u "$SERVICE_NAME" --since "1 hour ago" | grep -i error | wc -l)
    if [[ $error_count -eq 0 ]]; then
        echo "   ✅ 最近1小时无错误"
    else
        echo "   ⚠️  最近1小时有 $error_count 个错误"
    fi
}

health_check() {
    log_info "执行健康检查..."
    
    if curl -s "$BASE_URL/api/health" | jq . 2>/dev/null; then
        log_success "健康检查通过"
    else
        log_error "健康检查失败"
        return 1
    fi
}

performance_check() {
    log_info "执行性能检查..."
    
    # API响应时间测试
    local start_time=$(date +%s%N)
    curl -s "$BASE_URL/api/health" > /dev/null
    local end_time=$(date +%s%N)
    local response_time=$(((end_time - start_time) / 1000000))
    
    echo "API响应时间: ${response_time}ms"
    
    if [[ $response_time -lt 1000 ]]; then
        log_success "响应时间正常"
    else
        log_warning "响应时间较慢"
    fi
}

network_check() {
    log_info "执行网络检查..."
    
    # 检查端口监听
    if netstat -tlnp | grep -q ":2081 "; then
        log_success "端口2081正在监听"
    else
        log_error "端口2081未监听"
    fi
    
    # 检查防火墙
    if command -v ufw &> /dev/null; then
        ufw status | grep 2081 || log_warning "防火墙可能未开放端口2081"
    fi
}

dependencies_check() {
    log_info "检查依赖..."
    
    local missing_deps=()
    
    # 检查必要命令
    for cmd in curl systemctl journalctl; do
        if ! command -v "$cmd" &> /dev/null; then
            missing_deps+=("$cmd")
        fi
    done
    
    # 检查可选命令
    for cmd in jq bc yamllint; do
        if ! command -v "$cmd" &> /dev/null; then
            log_warning "可选依赖 $cmd 未安装"
        fi
    done
    
    if [[ ${#missing_deps[@]} -eq 0 ]]; then
        log_success "所有必要依赖已安装"
    else
        log_error "缺少依赖: ${missing_deps[*]}"
        return 1
    fi
}

# 维护操作函数
create_backup() {
    local backup_name="${1:-full-backup-$(date +%Y%m%d_%H%M%S)}"
    local backup_path="$BACKUP_DIR/$backup_name"
    
    log_info "创建完整备份: $backup_name"
    
    sudo mkdir -p "$backup_path"
    
    # 备份配置
    sudo cp -r "$CONFIG_DIR" "$backup_path/"
    
    # 备份日志（最近7天）
    sudo mkdir -p "$backup_path/logs"
    find "$LOG_DIR" -name "*.log" -mtime -7 -exec sudo cp {} "$backup_path/logs/" \; 2>/dev/null || true
    
    # 备份服务配置
    sudo systemctl cat "$SERVICE_NAME" > "$backup_path/service-config.txt" 2>/dev/null || true
    
    # 创建备份信息文件
    {
        echo "备份创建时间: $(date)"
        echo "服务版本: $(curl -s $BASE_URL/api/version 2>/dev/null | jq -r '.version // "unknown"' 2>/dev/null || echo "unknown")"
        echo "系统信息: $(uname -a)"
    } | sudo tee "$backup_path/backup-info.txt" > /dev/null
    
    log_success "备份创建完成: $backup_path"
}

restore_backup() {
    local backup_name="$1"
    
    if [[ -z "$backup_name" ]]; then
        log_error "请指定备份名称"
        log_info "可用备份:"
        ls -la "$BACKUP_DIR" 2>/dev/null || log_warning "未找到备份目录"
        return 1
    fi
    
    local backup_path="$BACKUP_DIR/$backup_name"
    
    if [[ ! -d "$backup_path" ]]; then
        log_error "备份不存在: $backup_path"
        return 1
    fi
    
    log_info "恢复备份: $backup_name"
    
    # 停止服务
    service_stop
    
    # 恢复配置
    sudo cp -r "$backup_path/config"/* "$CONFIG_DIR/"
    
    # 启动服务
    service_start
    
    log_success "备份恢复完成"
}

update_service() {
    local binary_path="$1"
    
    if [[ -z "$binary_path" ]]; then
        log_error "请指定新的二进制文件路径"
        return 1
    fi
    
    if [[ ! -f "$binary_path" ]]; then
        log_error "二进制文件不存在: $binary_path"
        return 1
    fi
    
    log_info "更新服务..."
    
    # 创建备份
    create_backup "pre-update-$(date +%Y%m%d_%H%M%S)"
    
    # 停止服务
    service_stop
    
    # 备份当前二进制文件
    sudo cp "$INSTALL_DIR/bin/kubelet-wuhrai-http" "$INSTALL_DIR/bin/kubelet-wuhrai-http.backup"
    
    # 更新二进制文件
    sudo cp "$binary_path" "$INSTALL_DIR/bin/kubelet-wuhrai-http"
    sudo chown kubelet-wuhrai:kubelet-wuhrai "$INSTALL_DIR/bin/kubelet-wuhrai-http"
    sudo chmod +x "$INSTALL_DIR/bin/kubelet-wuhrai-http"
    
    # 启动服务
    service_start
    
    # 验证更新
    sleep 5
    if curl -s -f "$BASE_URL/api/health" > /dev/null; then
        log_success "服务更新成功"
    else
        log_error "服务更新失败，正在回滚..."
        sudo cp "$INSTALL_DIR/bin/kubelet-wuhrai-http.backup" "$INSTALL_DIR/bin/kubelet-wuhrai-http"
        service_restart
        return 1
    fi
}

cleanup_system() {
    log_info "清理系统..."
    
    # 清理日志
    logs_clean
    
    # 清理旧备份（保留最近10个）
    if [[ -d "$BACKUP_DIR" ]]; then
        ls -t "$BACKUP_DIR" | tail -n +11 | xargs -I {} sudo rm -rf "$BACKUP_DIR/{}" 2>/dev/null || true
    fi
    
    # 清理临时文件
    sudo find /tmp -name "*kubelet-wuhrai*" -mtime +1 -delete 2>/dev/null || true
    
    log_success "系统清理完成"
}

reset_service() {
    log_warning "这将重置服务到初始状态，所有配置和数据将丢失！"
    read -p "确认重置？(yes/no): " confirm
    
    if [[ "$confirm" != "yes" ]]; then
        log_info "取消重置操作"
        return 0
    fi
    
    log_info "重置服务..."
    
    # 创建最后备份
    create_backup "pre-reset-$(date +%Y%m%d_%H%M%S)"
    
    # 停止服务
    service_stop
    
    # 重置配置
    sudo rm -rf "$CONFIG_DIR"/*
    sudo mkdir -p "$CONFIG_DIR"
    
    # 清理日志
    sudo rm -rf "$LOG_DIR"/*
    
    log_success "服务重置完成，请重新配置服务"
}

# 解析命令行参数
parse_args() {
    while [[ $# -gt 0 ]]; do
        case $1 in
            -f|--follow)
                FOLLOW=true
                shift
                ;;
            -n|--lines)
                LINES="$2"
                shift 2
                ;;
            --backup-name)
                BACKUP_NAME="$2"
                shift 2
                ;;
            -h|--help)
                show_help
                exit 0
                ;;
            *)
                break
                ;;
        esac
    done
}

# 主函数
main() {
    local command="$1"
    shift || true
    
    # 解析参数
    parse_args "$@"
    
    case "$command" in
        # 服务管理
        start) service_start ;;
        stop) service_stop ;;
        restart) service_restart ;;
        status) service_status ;;
        reload) service_reload ;;
        
        # 日志管理
        logs) logs_show "${LINES:-50}" ;;
        logs-follow) logs_follow ;;
        logs-error) logs_error "${LINES:-50}" ;;
        logs-clean) logs_clean ;;
        logs-rotate) logs_rotate ;;
        
        # 配置管理
        config-show) config_show ;;
        config-edit) config_edit "$1" ;;
        config-backup) config_backup "${BACKUP_NAME:-$1}" ;;
        config-restore) config_restore "${BACKUP_NAME:-$1}" ;;
        config-validate) config_validate ;;
        
        # 系统诊断
        diagnose) diagnose_system ;;
        health) health_check ;;
        performance) performance_check ;;
        network) network_check ;;
        dependencies) dependencies_check ;;
        
        # 维护操作
        backup) create_backup "${BACKUP_NAME:-$1}" ;;
        restore) restore_backup "${BACKUP_NAME:-$1}" ;;
        update) update_service "$1" ;;
        cleanup) cleanup_system ;;
        reset) reset_service ;;
        
        -h|--help|help) show_help ;;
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
