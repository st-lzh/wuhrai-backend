#!/bin/bash

# kubelet-wuhrai HTTP服务器内存泄漏检测脚本
# 长时间运行测试以检测内存泄漏问题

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
BASE_URL="http://localhost:2081"
SERVICE_NAME="kubelet-wuhrai-http"
TEST_DURATION="3600"  # 默认测试1小时
SAMPLE_INTERVAL="30"  # 每30秒采样一次
TEST_RESULTS_DIR="memory-test-results"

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
    echo "kubelet-wuhrai HTTP服务器内存泄漏检测脚本"
    echo ""
    echo "用法: $0 [选项]"
    echo ""
    echo "选项:"
    echo "  --url URL           服务器URL (默认: $BASE_URL)"
    echo "  --duration SECONDS  测试持续时间，秒 (默认: $TEST_DURATION)"
    echo "  --interval SECONDS  采样间隔，秒 (默认: $SAMPLE_INTERVAL)"
    echo "  --service NAME      服务名称 (默认: $SERVICE_NAME)"
    echo "  -h, --help          显示此帮助信息"
    echo ""
    echo "示例:"
    echo "  $0                                    # 默认1小时测试"
    echo "  $0 --duration 7200 --interval 60     # 2小时测试，每分钟采样"
    echo "  $0 --duration 1800                   # 30分钟测试"
}

# 检查依赖工具
check_dependencies() {
    log_info "检查测试依赖..."
    
    local missing_tools=()
    
    # 检查基础工具
    for tool in curl ps pgrep; do
        if ! command -v "$tool" &> /dev/null; then
            missing_tools+=("$tool")
        fi
    done
    
    if [[ ${#missing_tools[@]} -gt 0 ]]; then
        log_error "缺少必要工具: ${missing_tools[*]}"
        exit 1
    fi
    
    log_success "依赖检查通过"
}

# 获取进程PID
get_process_pid() {
    local pid=$(pgrep -f "$SERVICE_NAME" | head -1)
    if [[ -z "$pid" ]]; then
        log_error "未找到服务进程: $SERVICE_NAME"
        exit 1
    fi
    echo "$pid"
}

# 获取进程内存使用情况
get_memory_usage() {
    local pid="$1"
    
    if [[ ! -d "/proc/$pid" ]]; then
        log_error "进程 $pid 不存在"
        return 1
    fi
    
    # 从/proc/pid/status获取内存信息
    local vmrss=$(grep "VmRSS:" "/proc/$pid/status" 2>/dev/null | awk '{print $2}')
    local vmsize=$(grep "VmSize:" "/proc/$pid/status" 2>/dev/null | awk '{print $2}')
    local vmhwm=$(grep "VmHWM:" "/proc/$pid/status" 2>/dev/null | awk '{print $2}')
    local vmpeak=$(grep "VmPeak:" "/proc/$pid/status" 2>/dev/null | awk '{print $2}')
    
    # 转换为MB
    vmrss=$((vmrss / 1024))
    vmsize=$((vmsize / 1024))
    vmhwm=$((vmhwm / 1024))
    vmpeak=$((vmpeak / 1024))
    
    echo "$vmrss $vmsize $vmhwm $vmpeak"
}

# 获取系统内存使用情况
get_system_memory() {
    local mem_info=$(free -m | grep "Mem:")
    local total=$(echo "$mem_info" | awk '{print $2}')
    local used=$(echo "$mem_info" | awk '{print $3}')
    local available=$(echo "$mem_info" | awk '{print $7}')
    
    echo "$total $used $available"
}

# 发送测试请求
send_test_requests() {
    local health_url="$BASE_URL/api/health"
    local version_url="$BASE_URL/api/version"
    
    # 发送多个请求以产生内存分配
    for i in {1..10}; do
        curl -s "$health_url" > /dev/null 2>&1 || true
        curl -s "$version_url" > /dev/null 2>&1 || true
    done
}

# 初始化测试环境
setup_test_environment() {
    log_info "设置内存泄漏测试环境..."
    
    mkdir -p "$TEST_RESULTS_DIR"
    
    # 创建数据文件
    local timestamp=$(date +"%Y%m%d_%H%M%S")
    local data_file="$TEST_RESULTS_DIR/memory_data_$timestamp.csv"
    local log_file="$TEST_RESULTS_DIR/memory_test_$timestamp.log"
    
    # 写入CSV头部
    echo "timestamp,elapsed_seconds,rss_mb,vsize_mb,hwm_mb,peak_mb,sys_total_mb,sys_used_mb,sys_available_mb,cpu_percent" > "$data_file"
    
    echo "$data_file $log_file"
}

# 执行内存泄漏测试
run_memory_leak_test() {
    log_info "开始内存泄漏测试..."
    log_info "测试持续时间: ${TEST_DURATION}秒 ($(($TEST_DURATION / 60))分钟)"
    log_info "采样间隔: ${SAMPLE_INTERVAL}秒"
    
    # 设置测试环境
    local files=($(setup_test_environment))
    local data_file="${files[0]}"
    local log_file="${files[1]}"
    
    # 获取进程PID
    local pid=$(get_process_pid)
    log_info "监控进程PID: $pid"
    
    # 记录测试开始信息
    {
        echo "内存泄漏测试开始"
        echo "开始时间: $(date)"
        echo "进程PID: $pid"
        echo "服务URL: $BASE_URL"
        echo "测试持续时间: ${TEST_DURATION}秒"
        echo "采样间隔: ${SAMPLE_INTERVAL}秒"
        echo ""
    } >> "$log_file"
    
    local start_time=$(date +%s)
    local sample_count=0
    local initial_memory=""
    
    log_info "开始数据采集..."
    
    while true; do
        local current_time=$(date +%s)
        local elapsed=$((current_time - start_time))
        
        # 检查是否超过测试时间
        if [[ $elapsed -ge $TEST_DURATION ]]; then
            break
        fi
        
        # 发送测试请求
        send_test_requests
        
        # 获取内存使用情况
        local memory_info=($(get_memory_usage "$pid"))
        local system_info=($(get_system_memory))
        
        if [[ ${#memory_info[@]} -eq 4 ]] && [[ ${#system_info[@]} -eq 3 ]]; then
            local rss="${memory_info[0]}"
            local vsize="${memory_info[1]}"
            local hwm="${memory_info[2]}"
            local peak="${memory_info[3]}"
            
            local sys_total="${system_info[0]}"
            local sys_used="${system_info[1]}"
            local sys_available="${system_info[2]}"
            
            # 获取CPU使用率
            local cpu_percent=$(ps -p "$pid" -o %cpu --no-headers | tr -d ' ')
            
            # 记录初始内存使用
            if [[ -z "$initial_memory" ]]; then
                initial_memory="$rss"
                log_info "初始内存使用: ${rss}MB"
            fi
            
            # 写入数据
            local timestamp=$(date +"%Y-%m-%d %H:%M:%S")
            echo "$timestamp,$elapsed,$rss,$vsize,$hwm,$peak,$sys_total,$sys_used,$sys_available,$cpu_percent" >> "$data_file"
            
            sample_count=$((sample_count + 1))
            
            # 每10个样本显示一次进度
            if [[ $((sample_count % 10)) -eq 0 ]]; then
                local progress=$((elapsed * 100 / TEST_DURATION))
                local memory_change=$((rss - initial_memory))
                log_info "进度: ${progress}% | 当前内存: ${rss}MB | 内存变化: ${memory_change}MB | CPU: ${cpu_percent}%"
            fi
        else
            log_warning "无法获取内存信息，跳过此次采样"
        fi
        
        sleep "$SAMPLE_INTERVAL"
    done
    
    # 记录测试结束信息
    {
        echo ""
        echo "内存泄漏测试结束"
        echo "结束时间: $(date)"
        echo "总采样次数: $sample_count"
        echo "数据文件: $data_file"
    } >> "$log_file"
    
    log_success "内存泄漏测试完成"
    log_info "数据文件: $data_file"
    log_info "日志文件: $log_file"
    
    # 分析结果
    analyze_memory_data "$data_file" "$log_file" "$initial_memory"
}

# 分析内存数据
analyze_memory_data() {
    local data_file="$1"
    local log_file="$2"
    local initial_memory="$3"
    
    log_info "分析内存数据..."
    
    if [[ ! -f "$data_file" ]] || [[ $(wc -l < "$data_file") -le 1 ]]; then
        log_error "数据文件为空或不存在"
        return 1
    fi
    
    # 获取最后的内存使用情况
    local last_line=$(tail -n 1 "$data_file")
    local final_memory=$(echo "$last_line" | cut -d',' -f3)
    local max_memory=$(tail -n +2 "$data_file" | cut -d',' -f3 | sort -n | tail -1)
    local min_memory=$(tail -n +2 "$data_file" | cut -d',' -f3 | sort -n | head -1)
    
    # 计算内存变化
    local memory_change=$((final_memory - initial_memory))
    local memory_range=$((max_memory - min_memory))
    
    # 生成分析报告
    local analysis_file="${data_file%.*}_analysis.txt"
    
    {
        echo "内存泄漏测试分析报告"
        echo "====================="
        echo ""
        echo "测试概要:"
        echo "  初始内存使用: ${initial_memory}MB"
        echo "  最终内存使用: ${final_memory}MB"
        echo "  内存变化: ${memory_change}MB"
        echo "  最大内存使用: ${max_memory}MB"
        echo "  最小内存使用: ${min_memory}MB"
        echo "  内存使用范围: ${memory_range}MB"
        echo ""
        
        # 判断是否存在内存泄漏
        if [[ $memory_change -gt 50 ]]; then
            echo "⚠️  警告: 检测到可能的内存泄漏"
            echo "   内存增长: ${memory_change}MB"
            echo "   建议进一步调查内存使用模式"
        elif [[ $memory_change -gt 20 ]]; then
            echo "⚠️  注意: 内存使用有所增长"
            echo "   内存增长: ${memory_change}MB"
            echo "   建议继续监控"
        else
            echo "✅ 内存使用稳定"
            echo "   内存变化在正常范围内: ${memory_change}MB"
        fi
        
        echo ""
        echo "内存使用统计:"
        echo "  平均内存使用: $(tail -n +2 "$data_file" | cut -d',' -f3 | awk '{sum+=$1} END {printf "%.1f", sum/NR}')MB"
        echo "  内存使用标准差: $(tail -n +2 "$data_file" | cut -d',' -f3 | awk '{sum+=$1; sumsq+=$1*$1} END {printf "%.1f", sqrt(sumsq/NR - (sum/NR)^2)}')MB"
        
        echo ""
        echo "建议:"
        if [[ $memory_change -gt 50 ]]; then
            echo "  1. 检查代码中是否存在未释放的资源"
            echo "  2. 使用内存分析工具进行详细分析"
            echo "  3. 考虑增加内存限制和监控"
        elif [[ $memory_change -gt 20 ]]; then
            echo "  1. 继续长期监控内存使用情况"
            echo "  2. 在高负载情况下重复测试"
        else
            echo "  1. 内存使用正常，可以部署到生产环境"
            echo "  2. 建议定期进行内存泄漏测试"
        fi
        
    } > "$analysis_file"
    
    # 显示分析结果
    cat "$analysis_file"
    
    # 记录到日志文件
    echo "" >> "$log_file"
    cat "$analysis_file" >> "$log_file"
    
    log_success "分析报告已生成: $analysis_file"
}

# 解析命令行参数
parse_args() {
    while [[ $# -gt 0 ]]; do
        case $1 in
            --url)
                BASE_URL="$2"
                shift 2
                ;;
            --duration)
                TEST_DURATION="$2"
                shift 2
                ;;
            --interval)
                SAMPLE_INTERVAL="$2"
                shift 2
                ;;
            --service)
                SERVICE_NAME="$2"
                shift 2
                ;;
            -h|--help)
                show_help
                exit 0
                ;;
            *)
                log_error "未知参数: $1"
                show_help
                exit 1
                ;;
        esac
    done
}

# 清理函数
cleanup() {
    log_info "清理测试环境..."
    # 可以在这里添加清理逻辑
}

# 主函数
main() {
    # 解析参数
    parse_args "$@"
    
    # 设置信号处理
    trap cleanup EXIT INT TERM
    
    log_info "kubelet-wuhrai HTTP服务器内存泄漏检测"
    log_info "服务器URL: $BASE_URL"
    log_info "服务名称: $SERVICE_NAME"
    
    check_dependencies
    
    # 检查服务是否运行
    if ! curl -s -f "$BASE_URL/api/health" > /dev/null; then
        log_error "服务不可访问: $BASE_URL"
        log_info "请确保kubelet-wuhrai HTTP服务器正在运行"
        exit 1
    fi
    
    run_memory_leak_test
    
    log_success "内存泄漏检测完成！"
    log_info "结果文件保存在 $TEST_RESULTS_DIR/ 目录中"
}

# 执行主函数
main "$@"
