#!/bin/bash

# kubelet-wuhrai HTTP服务器监控脚本
# 提供实时监控、告警和运维支持功能

set -e

# 设置脚本权限
chmod +x "$0" 2>/dev/null || true

# 检查依赖
if ! command -v bc &> /dev/null; then
    echo "警告: bc命令未安装，某些计算功能可能不可用"
fi

# 颜色定义
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m' # No Color

# 配置变量
BASE_URL="http://localhost:2081"
SERVICE_NAME="kubelet-wuhrai-http"
MONITOR_INTERVAL="30"  # 监控间隔（秒）
LOG_FILE="/var/log/kubelet-wuhrai-monitor.log"
ALERT_EMAIL="admin@wuhr.ai"
METRICS_DIR="/opt/kubelet-wuhrai/metrics"

# 阈值配置
CPU_THRESHOLD=80
MEMORY_THRESHOLD=80
DISK_THRESHOLD=80
RESPONSE_TIME_THRESHOLD=5000  # 毫秒
ERROR_RATE_THRESHOLD=5        # 百分比

# 日志函数
log_info() {
    echo -e "${BLUE}[INFO]${NC} $1"
    echo "$(date '+%Y-%m-%d %H:%M:%S') [INFO] $1" >> "$LOG_FILE"
}

log_success() {
    echo -e "${GREEN}[SUCCESS]${NC} $1"
    echo "$(date '+%Y-%m-%d %H:%M:%S') [SUCCESS] $1" >> "$LOG_FILE"
}

log_warning() {
    echo -e "${YELLOW}[WARNING]${NC} $1"
    echo "$(date '+%Y-%m-%d %H:%M:%S') [WARNING] $1" >> "$LOG_FILE"
}

log_error() {
    echo -e "${RED}[ERROR]${NC} $1"
    echo "$(date '+%Y-%m-%d %H:%M:%S') [ERROR] $1" >> "$LOG_FILE"
}

# 显示帮助信息
show_help() {
    echo "kubelet-wuhrai HTTP服务器监控脚本"
    echo ""
    echo "用法: $0 [命令] [选项]"
    echo ""
    echo "命令:"
    echo "  monitor         启动实时监控"
    echo "  status          显示当前状态"
    echo "  metrics         显示性能指标"
    echo "  alerts          检查告警条件"
    echo "  dashboard       显示监控面板"
    echo "  export          导出监控数据"
    echo "  cleanup         清理旧的监控数据"
    echo ""
    echo "选项:"
    echo "  --url URL       服务器URL (默认: $BASE_URL)"
    echo "  --interval N    监控间隔秒数 (默认: $MONITOR_INTERVAL)"
    echo "  --email EMAIL   告警邮箱 (默认: $ALERT_EMAIL)"
    echo "  --duration N    监控持续时间秒数 (0=无限制)"
    echo "  -h, --help      显示此帮助信息"
    echo ""
    echo "示例:"
    echo "  $0 monitor                      # 启动实时监控"
    echo "  $0 status                       # 显示当前状态"
    echo "  $0 monitor --interval 60        # 每分钟监控一次"
    echo "  $0 dashboard                    # 显示监控面板"
}

# 初始化监控环境
init_monitoring() {
    log_info "初始化监控环境..."
    
    # 创建必要目录
    sudo mkdir -p "$METRICS_DIR"
    sudo mkdir -p "$(dirname "$LOG_FILE")"
    
    # 设置权限
    sudo touch "$LOG_FILE"
    sudo chmod 644 "$LOG_FILE"
    
    # 创建指标文件
    local timestamp=$(date +"%Y%m%d_%H%M%S")
    echo "timestamp,cpu_percent,memory_percent,disk_percent,response_time_ms,request_count,error_count,goroutines" > "$METRICS_DIR/metrics_$timestamp.csv"
    
    log_success "监控环境初始化完成"
}

# 获取系统指标
get_system_metrics() {
    local metrics=()
    
    # CPU使用率
    local cpu_usage=$(top -bn1 | grep "Cpu(s)" | awk '{print $2}' | sed 's/%us,//' | sed 's/,//')
    metrics[0]=${cpu_usage:-0}
    
    # 内存使用率
    local memory_info=$(free | grep Mem)
    local total_mem=$(echo "$memory_info" | awk '{print $2}')
    local used_mem=$(echo "$memory_info" | awk '{print $3}')
    local memory_percent=$(echo "scale=2; $used_mem * 100 / $total_mem" | bc -l 2>/dev/null || echo "0")
    metrics[1]=${memory_percent:-0}
    
    # 磁盘使用率
    local disk_usage=$(df /opt/kubelet-wuhrai 2>/dev/null | tail -1 | awk '{print $5}' | sed 's/%//' || echo "0")
    metrics[2]=${disk_usage:-0}
    
    echo "${metrics[@]}"
}

# 获取服务指标
get_service_metrics() {
    local metrics=()
    
    # API响应时间
    local start_time=$(date +%s%N)
    local health_response=$(curl -s -w "%{http_code}" "$BASE_URL/api/health" 2>/dev/null || echo "000")
    local end_time=$(date +%s%N)
    
    local response_time=$(((end_time - start_time) / 1000000))  # 转换为毫秒
    local http_code=${health_response: -3}
    
    metrics[0]=$response_time
    metrics[1]=$http_code
    
    # 从健康检查响应中提取指标
    if [[ "$http_code" == "200" ]]; then
        local health_data=$(echo "$health_response" | head -c -3)  # 移除HTTP状态码
        
        # 提取请求计数和错误计数（需要jq）
        if command -v jq &> /dev/null; then
            local request_count=$(echo "$health_data" | jq -r '.service.request_count // 0' 2>/dev/null || echo "0")
            local error_count=$(echo "$health_data" | jq -r '.service.error_count // 0' 2>/dev/null || echo "0")
            local goroutines=$(echo "$health_data" | jq -r '.service.goroutines // 0' 2>/dev/null || echo "0")
            
            metrics[2]=$request_count
            metrics[3]=$error_count
            metrics[4]=$goroutines
        else
            metrics[2]=0
            metrics[3]=0
            metrics[4]=0
        fi
    else
        metrics[2]=0
        metrics[3]=0
        metrics[4]=0
    fi
    
    echo "${metrics[@]}"
}

# 检查告警条件
check_alerts() {
    local alerts=()
    
    # 获取系统指标
    local sys_metrics=($(get_system_metrics))
    local cpu_percent=${sys_metrics[0]%.*}  # 去掉小数部分
    local memory_percent=${sys_metrics[1]%.*}
    local disk_percent=${sys_metrics[2]}
    
    # 获取服务指标
    local svc_metrics=($(get_service_metrics))
    local response_time=${svc_metrics[0]}
    local http_code=${svc_metrics[1]}
    local request_count=${svc_metrics[2]}
    local error_count=${svc_metrics[3]}
    
    # CPU告警
    if [[ $cpu_percent -gt $CPU_THRESHOLD ]]; then
        alerts+=("CPU使用率过高: ${cpu_percent}% (阈值: ${CPU_THRESHOLD}%)")
    fi
    
    # 内存告警
    if [[ ${memory_percent%.*} -gt $MEMORY_THRESHOLD ]]; then
        alerts+=("内存使用率过高: ${memory_percent}% (阈值: ${MEMORY_THRESHOLD}%)")
    fi
    
    # 磁盘告警
    if [[ $disk_percent -gt $DISK_THRESHOLD ]]; then
        alerts+=("磁盘使用率过高: ${disk_percent}% (阈值: ${DISK_THRESHOLD}%)")
    fi
    
    # 响应时间告警
    if [[ $response_time -gt $RESPONSE_TIME_THRESHOLD ]]; then
        alerts+=("API响应时间过长: ${response_time}ms (阈值: ${RESPONSE_TIME_THRESHOLD}ms)")
    fi
    
    # 服务状态告警
    if [[ "$http_code" != "200" ]]; then
        alerts+=("API健康检查失败: HTTP $http_code")
    fi
    
    # 错误率告警
    if [[ $request_count -gt 0 ]]; then
        local error_rate=$(echo "scale=2; $error_count * 100 / $request_count" | bc -l 2>/dev/null || echo "0")
        if (( $(echo "$error_rate > $ERROR_RATE_THRESHOLD" | bc -l 2>/dev/null || echo "0") )); then
            alerts+=("错误率过高: ${error_rate}% (阈值: ${ERROR_RATE_THRESHOLD}%)")
        fi
    fi
    
    echo "${alerts[@]}"
}

# 发送告警
send_alert() {
    local alert_message="$1"
    
    log_error "告警: $alert_message"
    
    # 发送邮件告警（如果配置了邮件）
    if command -v mail &> /dev/null && [[ -n "$ALERT_EMAIL" ]]; then
        echo "kubelet-wuhrai监控告警: $alert_message" | mail -s "kubelet-wuhrai告警" "$ALERT_EMAIL"
    fi
    
    # 可以在这里添加其他告警方式，如Slack、钉钉等
}

# 记录指标
record_metrics() {
    local timestamp=$(date '+%Y-%m-%d %H:%M:%S')
    local sys_metrics=($(get_system_metrics))
    local svc_metrics=($(get_service_metrics))
    
    # 找到最新的指标文件
    local latest_metrics_file=$(ls -t "$METRICS_DIR"/metrics_*.csv 2>/dev/null | head -1)
    
    if [[ -n "$latest_metrics_file" ]]; then
        echo "$timestamp,${sys_metrics[0]},${sys_metrics[1]},${sys_metrics[2]},${svc_metrics[0]},${svc_metrics[2]},${svc_metrics[3]},${svc_metrics[4]}" >> "$latest_metrics_file"
    fi
}

# 显示当前状态
show_status() {
    log_info "获取kubelet-wuhrai服务状态..."
    
    echo "=== kubelet-wuhrai HTTP服务器状态 ==="
    echo ""
    
    # 服务状态
    if systemctl is-active --quiet "$SERVICE_NAME"; then
        echo "✅ 服务状态: 运行中"
    else
        echo "❌ 服务状态: 已停止"
    fi
    
    # API状态
    local svc_metrics=($(get_service_metrics))
    local response_time=${svc_metrics[0]}
    local http_code=${svc_metrics[1]}
    
    if [[ "$http_code" == "200" ]]; then
        echo "✅ API状态: 正常 (响应时间: ${response_time}ms)"
    else
        echo "❌ API状态: 异常 (HTTP $http_code)"
    fi
    
    # 系统资源
    local sys_metrics=($(get_system_metrics))
    echo ""
    echo "📊 系统资源:"
    echo "  CPU使用率: ${sys_metrics[0]}%"
    echo "  内存使用率: ${sys_metrics[1]}%"
    echo "  磁盘使用率: ${sys_metrics[2]}%"
    
    # 服务指标
    echo ""
    echo "📈 服务指标:"
    echo "  请求总数: ${svc_metrics[2]}"
    echo "  错误总数: ${svc_metrics[3]}"
    echo "  协程数量: ${svc_metrics[4]}"
    
    # 检查告警
    local alerts=($(check_alerts))
    if [[ ${#alerts[@]} -gt 0 ]]; then
        echo ""
        echo "⚠️  当前告警:"
        for alert in "${alerts[@]}"; do
            echo "  - $alert"
        done
    else
        echo ""
        echo "✅ 无告警"
    fi
}

# 显示性能指标
show_metrics() {
    log_info "显示性能指标..."
    
    # 查找最新的指标文件
    local latest_metrics_file=$(ls -t "$METRICS_DIR"/metrics_*.csv 2>/dev/null | head -1)
    
    if [[ -z "$latest_metrics_file" ]]; then
        log_warning "未找到指标文件"
        return 1
    fi
    
    echo "=== 性能指标 (最近10条记录) ==="
    echo ""
    
    # 显示表头
    echo "时间                 CPU%   内存%  磁盘%  响应时间(ms)  请求数   错误数   协程数"
    echo "-------------------- ------ ------ ------ ------------ -------- -------- --------"
    
    # 显示最近10条记录
    tail -n 10 "$latest_metrics_file" | while IFS=',' read -r timestamp cpu memory disk response_time requests errors goroutines; do
        printf "%-20s %-6s %-6s %-6s %-12s %-8s %-8s %-8s\n" \
            "$timestamp" "$cpu" "$memory" "$disk" "$response_time" "$requests" "$errors" "$goroutines"
    done
}

# 显示监控面板
show_dashboard() {
    while true; do
        clear
        echo "=== kubelet-wuhrai 监控面板 ==="
        echo "更新时间: $(date)"
        echo ""
        
        show_status
        
        echo ""
        echo "按 Ctrl+C 退出监控面板"
        echo "下次更新: $MONITOR_INTERVAL 秒后"
        
        sleep "$MONITOR_INTERVAL"
    done
}

# 启动监控
start_monitoring() {
    local duration="${1:-0}"  # 0表示无限制
    
    log_info "启动kubelet-wuhrai监控..."
    log_info "监控间隔: ${MONITOR_INTERVAL}秒"
    if [[ $duration -gt 0 ]]; then
        log_info "监控持续时间: ${duration}秒"
    else
        log_info "监控持续时间: 无限制"
    fi
    
    local start_time=$(date +%s)
    local iteration=0
    
    while true; do
        iteration=$((iteration + 1))
        
        # 记录指标
        record_metrics
        
        # 检查告警
        local alerts=($(check_alerts))
        for alert in "${alerts[@]}"; do
            send_alert "$alert"
        done
        
        # 显示进度
        if [[ $((iteration % 10)) -eq 0 ]]; then
            log_info "监控进行中... (第 $iteration 次检查)"
        fi
        
        # 检查是否达到持续时间限制
        if [[ $duration -gt 0 ]]; then
            local current_time=$(date +%s)
            local elapsed=$((current_time - start_time))
            if [[ $elapsed -ge $duration ]]; then
                log_info "监控时间到达，停止监控"
                break
            fi
        fi
        
        sleep "$MONITOR_INTERVAL"
    done
}

# 导出监控数据
export_metrics() {
    local output_file="${1:-kubelet-wuhrai-metrics-$(date +%Y%m%d_%H%M%S).csv}"
    
    log_info "导出监控数据到: $output_file"
    
    # 合并所有指标文件
    {
        echo "timestamp,cpu_percent,memory_percent,disk_percent,response_time_ms,request_count,error_count,goroutines"
        find "$METRICS_DIR" -name "metrics_*.csv" -exec tail -n +2 {} \; | sort
    } > "$output_file"
    
    local line_count=$(wc -l < "$output_file")
    log_success "导出完成，共 $((line_count - 1)) 条记录"
}

# 清理旧数据
cleanup_old_data() {
    local days="${1:-7}"  # 默认保留7天
    
    log_info "清理 $days 天前的监控数据..."
    
    # 清理指标文件
    find "$METRICS_DIR" -name "metrics_*.csv" -mtime +$days -delete
    
    # 清理日志文件（保留最近的日志）
    if [[ -f "$LOG_FILE" ]]; then
        tail -n 1000 "$LOG_FILE" > "${LOG_FILE}.tmp"
        mv "${LOG_FILE}.tmp" "$LOG_FILE"
    fi
    
    log_success "清理完成"
}

# 解析命令行参数
parse_args() {
    while [[ $# -gt 0 ]]; do
        case $1 in
            --url)
                BASE_URL="$2"
                shift 2
                ;;
            --interval)
                MONITOR_INTERVAL="$2"
                shift 2
                ;;
            --email)
                ALERT_EMAIL="$2"
                shift 2
                ;;
            --duration)
                DURATION="$2"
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
    
    # 初始化监控环境
    init_monitoring
    
    case "$command" in
        monitor)
            start_monitoring "${DURATION:-0}"
            ;;
        status)
            show_status
            ;;
        metrics)
            show_metrics
            ;;
        alerts)
            local alerts=($(check_alerts))
            if [[ ${#alerts[@]} -gt 0 ]]; then
                echo "当前告警:"
                for alert in "${alerts[@]}"; do
                    echo "  - $alert"
                done
            else
                echo "无告警"
            fi
            ;;
        dashboard)
            show_dashboard
            ;;
        export)
            export_metrics "$1"
            ;;
        cleanup)
            cleanup_old_data "${1:-7}"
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
