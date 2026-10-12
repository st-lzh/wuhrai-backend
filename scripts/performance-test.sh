#!/bin/bash

# kubelet-wuhrai HTTP服务器性能测试脚本
# 包括压力测试、并发测试和性能基准测试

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
TEST_DURATION="60s"
CONCURRENT_USERS="10"
MAX_CONCURRENT_USERS="100"
TEST_RESULTS_DIR="test-results"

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
    echo "kubelet-wuhrai HTTP服务器性能测试脚本"
    echo ""
    echo "用法: $0 [命令] [选项]"
    echo ""
    echo "命令:"
    echo "  health          健康检查测试"
    echo "  load            负载测试"
    echo "  stress          压力测试"
    echo "  concurrent      并发测试"
    echo "  benchmark       基准测试"
    echo "  all             运行所有测试"
    echo ""
    echo "选项:"
    echo "  --url URL       服务器URL (默认: $BASE_URL)"
    echo "  --duration TIME 测试持续时间 (默认: $TEST_DURATION)"
    echo "  --users N       并发用户数 (默认: $CONCURRENT_USERS)"
    echo "  --max-users N   最大并发用户数 (默认: $MAX_CONCURRENT_USERS)"
    echo ""
    echo "示例:"
    echo "  $0 health                           # 健康检查测试"
    echo "  $0 load --users 20 --duration 30s  # 20用户负载测试30秒"
    echo "  $0 benchmark                        # 基准测试"
    echo "  $0 all                              # 运行所有测试"
}

# 检查依赖工具
check_dependencies() {
    log_info "检查测试依赖..."
    
    local missing_tools=()
    
    # 检查curl
    if ! command -v curl &> /dev/null; then
        missing_tools+=("curl")
    fi
    
    # 检查ab (Apache Bench)
    if ! command -v ab &> /dev/null; then
        missing_tools+=("apache2-utils (ab)")
    fi
    
    # 检查wrk (可选)
    if ! command -v wrk &> /dev/null; then
        log_warning "wrk未安装，将跳过部分高级测试"
    fi
    
    # 检查jq (可选)
    if ! command -v jq &> /dev/null; then
        log_warning "jq未安装，JSON响应将不会格式化"
    fi
    
    if [[ ${#missing_tools[@]} -gt 0 ]]; then
        log_error "缺少必要工具: ${missing_tools[*]}"
        log_info "请安装缺少的工具："
        log_info "Ubuntu/Debian: sudo apt-get install curl apache2-utils wrk jq"
        log_info "CentOS/RHEL: sudo yum install curl httpd-tools jq"
        exit 1
    fi
    
    log_success "依赖检查通过"
}

# 检查服务状态
check_service() {
    log_info "检查服务状态..."
    
    local health_url="$BASE_URL/api/health"
    
    if curl -s -f "$health_url" > /dev/null; then
        log_success "服务正常运行"
        
        # 显示服务信息
        local response=$(curl -s "$health_url")
        if command -v jq &> /dev/null; then
            echo "$response" | jq .
        else
            echo "$response"
        fi
    else
        log_error "服务不可访问: $health_url"
        log_info "请确保kubelet-wuhrai HTTP服务器正在运行"
        exit 1
    fi
}

# 创建测试结果目录
setup_test_environment() {
    log_info "设置测试环境..."
    
    mkdir -p "$TEST_RESULTS_DIR"
    
    # 记录测试开始时间
    echo "测试开始时间: $(date)" > "$TEST_RESULTS_DIR/test-summary.txt"
    echo "服务器URL: $BASE_URL" >> "$TEST_RESULTS_DIR/test-summary.txt"
    echo "" >> "$TEST_RESULTS_DIR/test-summary.txt"
    
    log_success "测试环境设置完成"
}

# 健康检查测试
test_health_check() {
    log_info "执行健康检查测试..."
    
    local health_url="$BASE_URL/api/health"
    local version_url="$BASE_URL/api/version"
    
    echo "=== 健康检查测试 ===" >> "$TEST_RESULTS_DIR/health-test.txt"
    echo "测试时间: $(date)" >> "$TEST_RESULTS_DIR/health-test.txt"
    echo "" >> "$TEST_RESULTS_DIR/health-test.txt"
    
    # 测试健康检查端点
    log_info "测试健康检查端点..."
    local start_time=$(date +%s%N)
    local health_response=$(curl -s -w "%{http_code}|%{time_total}" "$health_url")
    local end_time=$(date +%s%N)
    
    local http_code=$(echo "$health_response" | tail -c 10 | cut -d'|' -f1)
    local response_time=$(echo "$health_response" | tail -c 10 | cut -d'|' -f2)
    local response_body=$(echo "$health_response" | head -c -10)
    
    echo "健康检查端点测试:" >> "$TEST_RESULTS_DIR/health-test.txt"
    echo "  HTTP状态码: $http_code" >> "$TEST_RESULTS_DIR/health-test.txt"
    echo "  响应时间: ${response_time}s" >> "$TEST_RESULTS_DIR/health-test.txt"
    echo "  响应内容: $response_body" >> "$TEST_RESULTS_DIR/health-test.txt"
    echo "" >> "$TEST_RESULTS_DIR/health-test.txt"
    
    # 测试版本信息端点
    log_info "测试版本信息端点..."
    local version_response=$(curl -s -w "%{http_code}|%{time_total}" "$version_url")
    local version_http_code=$(echo "$version_response" | tail -c 10 | cut -d'|' -f1)
    local version_response_time=$(echo "$version_response" | tail -c 10 | cut -d'|' -f2)
    local version_response_body=$(echo "$version_response" | head -c -10)
    
    echo "版本信息端点测试:" >> "$TEST_RESULTS_DIR/health-test.txt"
    echo "  HTTP状态码: $version_http_code" >> "$TEST_RESULTS_DIR/health-test.txt"
    echo "  响应时间: ${version_response_time}s" >> "$TEST_RESULTS_DIR/health-test.txt"
    echo "  响应内容: $version_response_body" >> "$TEST_RESULTS_DIR/health-test.txt"
    echo "" >> "$TEST_RESULTS_DIR/health-test.txt"
    
    if [[ "$http_code" == "200" ]] && [[ "$version_http_code" == "200" ]]; then
        log_success "健康检查测试通过"
    else
        log_error "健康检查测试失败"
        return 1
    fi
}

# 负载测试
test_load() {
    log_info "执行负载测试 (用户数: $CONCURRENT_USERS, 持续时间: $TEST_DURATION)..."
    
    local health_url="$BASE_URL/api/health"
    local requests_total=$(($(echo "$TEST_DURATION" | sed 's/s//') * CONCURRENT_USERS))
    
    echo "=== 负载测试 ===" >> "$TEST_RESULTS_DIR/load-test.txt"
    echo "测试时间: $(date)" >> "$TEST_RESULTS_DIR/load-test.txt"
    echo "并发用户数: $CONCURRENT_USERS" >> "$TEST_RESULTS_DIR/load-test.txt"
    echo "测试持续时间: $TEST_DURATION" >> "$TEST_RESULTS_DIR/load-test.txt"
    echo "" >> "$TEST_RESULTS_DIR/load-test.txt"
    
    # 使用Apache Bench进行负载测试
    log_info "使用Apache Bench进行负载测试..."
    ab -n "$requests_total" -c "$CONCURRENT_USERS" -g "$TEST_RESULTS_DIR/load-test.gnuplot" "$health_url" > "$TEST_RESULTS_DIR/load-test-ab.txt" 2>&1
    
    # 提取关键指标
    local rps=$(grep "Requests per second" "$TEST_RESULTS_DIR/load-test-ab.txt" | awk '{print $4}')
    local mean_time=$(grep "Time per request" "$TEST_RESULTS_DIR/load-test-ab.txt" | head -1 | awk '{print $4}')
    local failed_requests=$(grep "Failed requests" "$TEST_RESULTS_DIR/load-test-ab.txt" | awk '{print $3}')
    
    echo "负载测试结果:" >> "$TEST_RESULTS_DIR/load-test.txt"
    echo "  每秒请求数: $rps" >> "$TEST_RESULTS_DIR/load-test.txt"
    echo "  平均响应时间: ${mean_time}ms" >> "$TEST_RESULTS_DIR/load-test.txt"
    echo "  失败请求数: $failed_requests" >> "$TEST_RESULTS_DIR/load-test.txt"
    echo "" >> "$TEST_RESULTS_DIR/load-test.txt"
    
    log_success "负载测试完成 - RPS: $rps, 平均响应时间: ${mean_time}ms"
}

# 压力测试
test_stress() {
    log_info "执行压力测试 (逐步增加负载)..."
    
    local health_url="$BASE_URL/api/health"
    
    echo "=== 压力测试 ===" >> "$TEST_RESULTS_DIR/stress-test.txt"
    echo "测试时间: $(date)" >> "$TEST_RESULTS_DIR/stress-test.txt"
    echo "" >> "$TEST_RESULTS_DIR/stress-test.txt"
    
    # 逐步增加并发用户数
    local user_levels=(1 5 10 20 50 100)
    
    for users in "${user_levels[@]}"; do
        if [[ $users -gt $MAX_CONCURRENT_USERS ]]; then
            break
        fi
        
        log_info "测试 $users 并发用户..."
        
        local requests=$((users * 10))  # 每个用户10个请求
        
        # 执行测试
        ab -n "$requests" -c "$users" "$health_url" > "$TEST_RESULTS_DIR/stress-test-${users}users.txt" 2>&1
        
        # 提取结果
        local rps=$(grep "Requests per second" "$TEST_RESULTS_DIR/stress-test-${users}users.txt" | awk '{print $4}')
        local mean_time=$(grep "Time per request" "$TEST_RESULTS_DIR/stress-test-${users}users.txt" | head -1 | awk '{print $4}')
        local failed=$(grep "Failed requests" "$TEST_RESULTS_DIR/stress-test-${users}users.txt" | awk '{print $3}')
        
        echo "$users 并发用户测试结果:" >> "$TEST_RESULTS_DIR/stress-test.txt"
        echo "  每秒请求数: $rps" >> "$TEST_RESULTS_DIR/stress-test.txt"
        echo "  平均响应时间: ${mean_time}ms" >> "$TEST_RESULTS_DIR/stress-test.txt"
        echo "  失败请求数: $failed" >> "$TEST_RESULTS_DIR/stress-test.txt"
        echo "" >> "$TEST_RESULTS_DIR/stress-test.txt"
        
        log_info "$users 用户 - RPS: $rps, 响应时间: ${mean_time}ms, 失败: $failed"
        
        # 短暂休息
        sleep 2
    done
    
    log_success "压力测试完成"
}

# 并发测试
test_concurrent() {
    log_info "执行并发测试..."
    
    if ! command -v wrk &> /dev/null; then
        log_warning "wrk未安装，使用Apache Bench进行并发测试"
        test_load
        return
    fi
    
    local health_url="$BASE_URL/api/health"
    
    echo "=== 并发测试 (wrk) ===" >> "$TEST_RESULTS_DIR/concurrent-test.txt"
    echo "测试时间: $(date)" >> "$TEST_RESULTS_DIR/concurrent-test.txt"
    echo "并发连接数: $CONCURRENT_USERS" >> "$TEST_RESULTS_DIR/concurrent-test.txt"
    echo "测试持续时间: $TEST_DURATION" >> "$TEST_RESULTS_DIR/concurrent-test.txt"
    echo "" >> "$TEST_RESULTS_DIR/concurrent-test.txt"
    
    # 使用wrk进行并发测试
    log_info "使用wrk进行并发测试..."
    wrk -t4 -c"$CONCURRENT_USERS" -d"$TEST_DURATION" --latency "$health_url" > "$TEST_RESULTS_DIR/concurrent-test-wrk.txt" 2>&1
    
    # 复制结果到汇总文件
    cat "$TEST_RESULTS_DIR/concurrent-test-wrk.txt" >> "$TEST_RESULTS_DIR/concurrent-test.txt"
    
    log_success "并发测试完成"
}

# 基准测试
test_benchmark() {
    log_info "执行基准测试..."
    
    echo "=== 基准测试 ===" >> "$TEST_RESULTS_DIR/benchmark.txt"
    echo "测试时间: $(date)" >> "$TEST_RESULTS_DIR/benchmark.txt"
    echo "" >> "$TEST_RESULTS_DIR/benchmark.txt"
    
    # 单个请求延迟测试
    log_info "测试单个请求延迟..."
    local health_url="$BASE_URL/api/health"
    local total_time=0
    local requests=10
    
    for i in $(seq 1 $requests); do
        local start_time=$(date +%s%N)
        curl -s "$health_url" > /dev/null
        local end_time=$(date +%s%N)
        local request_time=$(((end_time - start_time) / 1000000))  # 转换为毫秒
        total_time=$((total_time + request_time))
    done
    
    local avg_latency=$((total_time / requests))
    
    echo "单个请求延迟测试 ($requests 次请求):" >> "$TEST_RESULTS_DIR/benchmark.txt"
    echo "  平均延迟: ${avg_latency}ms" >> "$TEST_RESULTS_DIR/benchmark.txt"
    echo "  总时间: ${total_time}ms" >> "$TEST_RESULTS_DIR/benchmark.txt"
    echo "" >> "$TEST_RESULTS_DIR/benchmark.txt"
    
    # 吞吐量测试
    log_info "测试最大吞吐量..."
    ab -n 1000 -c 50 "$health_url" > "$TEST_RESULTS_DIR/benchmark-throughput.txt" 2>&1
    
    local max_rps=$(grep "Requests per second" "$TEST_RESULTS_DIR/benchmark-throughput.txt" | awk '{print $4}')
    
    echo "最大吞吐量测试:" >> "$TEST_RESULTS_DIR/benchmark.txt"
    echo "  最大RPS: $max_rps" >> "$TEST_RESULTS_DIR/benchmark.txt"
    echo "" >> "$TEST_RESULTS_DIR/benchmark.txt"
    
    log_success "基准测试完成 - 平均延迟: ${avg_latency}ms, 最大RPS: $max_rps"
}

# 生成测试报告
generate_report() {
    log_info "生成测试报告..."
    
    local report_file="$TEST_RESULTS_DIR/performance-report.md"
    
    cat > "$report_file" << EOF
# kubelet-wuhrai HTTP服务器性能测试报告

## 测试概述

- **测试时间**: $(date)
- **服务器URL**: $BASE_URL
- **测试持续时间**: $TEST_DURATION
- **并发用户数**: $CONCURRENT_USERS
- **最大并发用户数**: $MAX_CONCURRENT_USERS

## 测试结果汇总

### 健康检查测试
$(cat "$TEST_RESULTS_DIR/health-test.txt" 2>/dev/null || echo "未执行")

### 负载测试
$(cat "$TEST_RESULTS_DIR/load-test.txt" 2>/dev/null || echo "未执行")

### 压力测试
$(cat "$TEST_RESULTS_DIR/stress-test.txt" 2>/dev/null || echo "未执行")

### 并发测试
$(cat "$TEST_RESULTS_DIR/concurrent-test.txt" 2>/dev/null || echo "未执行")

### 基准测试
$(cat "$TEST_RESULTS_DIR/benchmark.txt" 2>/dev/null || echo "未执行")

## 性能指标总结

基于测试结果，kubelet-wuhrai HTTP服务器的性能指标如下：

- **平均响应时间**: 查看各测试结果
- **最大吞吐量**: 查看基准测试结果
- **并发处理能力**: 查看压力测试结果
- **稳定性**: 查看失败请求统计

## 建议

1. 根据实际负载调整服务器配置
2. 监控内存和CPU使用情况
3. 考虑使用负载均衡器分散请求
4. 定期进行性能测试以监控性能变化

---
*报告生成时间: $(date)*
EOF

    log_success "测试报告已生成: $report_file"
}

# 清理测试环境
cleanup() {
    log_info "清理测试环境..."
    
    # 可以在这里添加清理逻辑
    # 例如：停止测试进程、清理临时文件等
    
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
            --duration)
                TEST_DURATION="$2"
                shift 2
                ;;
            --users)
                CONCURRENT_USERS="$2"
                shift 2
                ;;
            --max-users)
                MAX_CONCURRENT_USERS="$2"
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
    
    # 设置信号处理
    trap cleanup EXIT
    
    case "$command" in
        health)
            check_dependencies
            check_service
            setup_test_environment
            test_health_check
            generate_report
            ;;
        load)
            check_dependencies
            check_service
            setup_test_environment
            test_load
            generate_report
            ;;
        stress)
            check_dependencies
            check_service
            setup_test_environment
            test_stress
            generate_report
            ;;
        concurrent)
            check_dependencies
            check_service
            setup_test_environment
            test_concurrent
            generate_report
            ;;
        benchmark)
            check_dependencies
            check_service
            setup_test_environment
            test_benchmark
            generate_report
            ;;
        all)
            check_dependencies
            check_service
            setup_test_environment
            test_health_check
            test_load
            test_stress
            test_concurrent
            test_benchmark
            generate_report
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
    
    log_success "性能测试完成！结果保存在 $TEST_RESULTS_DIR/ 目录中"
}

# 执行主函数
main "$@"
