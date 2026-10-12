#!/bin/bash

# kubelet-wuhrai CentOS 7.9 简化打包脚本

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
VERSION=${1:-"1.0.0"}
BUILD_DATE=$(date +"%Y%m%d_%H%M%S")
PACKAGE_NAME="kubelet-wuhrai-centos7-v${VERSION}"
BUILD_DIR="./build"
PACKAGE_DIR="${BUILD_DIR}/${PACKAGE_NAME}"

# 检查Go环境
check_go_env() {
    log_info "检查Go环境..."
    if ! command -v go &> /dev/null; then
        log_error "Go未安装或不在PATH中"
        exit 1
    fi
    
    GO_VERSION=$(go version | awk '{print $3}')
    log_success "Go版本: $GO_VERSION"
}

# 清理构建目录
clean_build_dir() {
    log_info "清理构建目录..."
    rm -rf "$BUILD_DIR"
    mkdir -p "$PACKAGE_DIR"
}

# 交叉编译
build_binary() {
    log_info "开始交叉编译 (Linux AMD64)..."
    
    export CGO_ENABLED=0
    export GOOS=linux
    export GOARCH=amd64
    
    go build -ldflags "-X main.version=${VERSION} -X main.buildDate=${BUILD_DATE}" \
        -o "${PACKAGE_DIR}/kubelet-wuhrai" ./cmd
    
    if [ $? -eq 0 ]; then
        log_success "编译完成"
    else
        log_error "编译失败"
        exit 1
    fi
    
    # 检查二进制文件
    if [ -f "${PACKAGE_DIR}/kubelet-wuhrai" ]; then
        chmod +x "${PACKAGE_DIR}/kubelet-wuhrai"
        log_success "二进制文件创建成功: ${PACKAGE_DIR}/kubelet-wuhrai"
    else
        log_error "二进制文件创建失败"
        exit 1
    fi
}

# 创建启动脚本
create_start_script() {
    log_info "创建启动脚本..."

    cat > "${PACKAGE_DIR}/start.sh" << 'EOF'
#!/bin/bash

# kubelet-wuhrai 启动脚本
# CentOS 7.9 版本

# 获取脚本所在目录
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

echo "========================================"
echo "  kubelet-wuhrai HTTP 服务器"
echo "========================================"
echo ""

# 检查是否设置了API密钥
if [ -z "$DEEPSEEK_API_KEY" ] && [ -z "$OPENAI_API_KEY" ] && [ -z "$QWEN_API_KEY" ] && [ -z "$DOUBAO_API_KEY" ] && [ -z "$GEMINI_API_KEY" ] && [ -z "$OPENROUTER_API_KEY" ]; then
    echo "⚠️  警告：未检测到任何API密钥环境变量"
    echo ""
    echo "📋 支持的API密钥设置方式："
    echo ""
    echo "1️⃣  服务器端设置（推荐用于生产环境）："
    echo "   export DEEPSEEK_API_KEY=\"your-api-key\""
    echo "   export OPENAI_API_KEY=\"your-api-key\""
    echo "   export QWEN_API_KEY=\"your-api-key\""
    echo "   export DOUBAO_API_KEY=\"your-api-key\""
    echo "   export GEMINI_API_KEY=\"your-api-key\""
    echo "   export OPENROUTER_API_KEY=\"your-api-key\""
    echo ""
    echo "2️⃣  前端动态传递（支持动态切换云厂商）："
    echo "   在HTTP请求的config对象中传递apiKey"
    echo "   详见README.md中的使用示例"
    echo ""
    echo "🚀 服务将启动，但需要通过以上方式之一设置API密钥才能正常工作"
    echo ""
else
    echo "✅ 检测到API密钥环境变量，服务即将启动..."
    echo ""
fi

# 启动服务，保持原有的命令行参数
echo "🔥 启动HTTP服务器..."
echo "   地址: http://0.0.0.0:2081"
echo "   健康检查: http://localhost:2081/api/health"
echo ""

"${SCRIPT_DIR}/kubelet-wuhrai" --http-server --llm-provider deepseek -v=2 --http-host 0.0.0.0 --http-port 2081

EOF

    chmod +x "${PACKAGE_DIR}/start.sh"
    log_success "启动脚本创建完成"
}

# 创建README文档
create_readme() {
    log_info "创建README文档..."
    
    cat > "${PACKAGE_DIR}/README.md" << 'EOF'
# kubelet-wuhrai CentOS 7.9 部署包

## 🚀 快速开始

### 1. 启动服务
```bash
# 使用启动脚本（推荐）
./start.sh

# 或直接运行
./kubelet-wuhrai --http-server --llm-provider deepseek -v=2 --http-host 0.0.0.0 --http-port 2081
```

### 2. 访问服务
- **HTTP API**: http://localhost:2081
- **健康检查**: http://localhost:2081/api/health

## 🔑 API密钥配置

kubelet-wuhrai支持两种API密钥设置方式，支持动态切换云厂商：

### 方式1：服务器端环境变量（推荐用于生产环境）

```bash
# 设置任意一个或多个云厂商的API密钥
export DEEPSEEK_API_KEY="your-deepseek-api-key"
export OPENAI_API_KEY="your-openai-api-key"
export QWEN_API_KEY="your-qwen-api-key"
export DOUBAO_API_KEY="your-doubao-api-key"
export GEMINI_API_KEY="your-gemini-api-key"
export OPENROUTER_API_KEY="your-openrouter-api-key"

# 然后启动服务
./start.sh
```

### 方式2：前端动态传递（支持动态切换）

在HTTP请求中通过config对象传递API密钥，可以动态切换不同的云厂商：

```bash
# 使用DeepSeek
curl -X POST http://localhost:2081/api/query \
  -H "Content-Type: application/json" \
  -d '{
    "query": "查看系统信息",
    "config": {
      "provider": "deepseek",
      "apiKey": "your-deepseek-api-key"
    }
  }'

# 动态切换到OpenAI
curl -X POST http://localhost:2081/api/query \
  -H "Content-Type: application/json" \
  -d '{
    "query": "获取集群信息",
    "config": {
      "provider": "openai",
      "apiKey": "your-openai-api-key",
      "model": "gpt-4"
    }
  }'
```

## 🛠️ 工具模式使用

### Linux模式（只使用bash工具）
```bash
curl -X POST http://localhost:2081/api/linux/query \
  -H "Content-Type: application/json" \
  -d '{"query": "查看系统信息"}'
```

### K8s模式（只使用kubectl工具）
```bash
curl -X POST http://localhost:2081/api/k8s/query \
  -H "Content-Type: application/json" \
  -d '{"query": "获取集群信息"}'
```

### 通用模式（支持参数控制）
```bash
# Linux模式
curl -X POST http://localhost:2081/api/query \
  -H "Content-Type: application/json" \
  -d '{"query": "查看磁盘使用", "isK8sMode": false}'

# K8s模式
curl -X POST http://localhost:2081/api/query \
  -H "Content-Type: application/json" \
  -d '{"query": "获取pods", "isK8sMode": true}'
```

## 🌐 支持的云厂商

- **DeepSeek** (默认，成本低)
- **OpenAI** (功能强大)
- **通义千问** (国产化)
- **豆包** (字节跳动)
- **Google Gemini** (Google)
- **OpenRouter** (模型最全)

## 📝 注意事项

1. **API密钥安全**：生产环境建议使用环境变量方式
2. **防火墙配置**：确保2081端口可访问
3. **Kubernetes集群**：如需K8s功能，请配置正确的kubeconfig
4. **动态切换**：可在同一服务中使用不同云厂商的API

EOF

    log_success "README文档创建完成"
}

# 打包
create_package() {
    log_info "创建部署包..."
    
    cd "$BUILD_DIR"
    tar -czf "${PACKAGE_NAME}.tar.gz" "$PACKAGE_NAME"
    
    # 生成MD5校验
    md5sum "${PACKAGE_NAME}.tar.gz" > "${PACKAGE_NAME}.tar.gz.md5"
    
    log_success "部署包创建完成: ${BUILD_DIR}/${PACKAGE_NAME}.tar.gz"
    
    # 显示包信息
    echo ""
    echo "📦 部署包信息："
    echo "   文件名: ${PACKAGE_NAME}.tar.gz"
    echo "   大小: $(du -h ${PACKAGE_NAME}.tar.gz | cut -f1)"
    echo "   MD5: $(cat ${PACKAGE_NAME}.tar.gz.md5 | cut -d' ' -f1)"
    echo ""
}

# 主函数
main() {
    echo "========================================"
    echo "  kubelet-wuhrai CentOS 7.9 简化打包"
    echo "  版本: $VERSION"
    echo "  构建时间: $BUILD_DATE"
    echo "========================================"
    
    check_go_env
    clean_build_dir
    build_binary
    create_start_script
    create_readme
    create_package
    
    log_success "🎉 打包完成！"
    echo ""
    echo "📋 使用方法："
    echo "1. 上传 ${BUILD_DIR}/${PACKAGE_NAME}.tar.gz 到CentOS 7.9服务器"
    echo "2. 解压: tar -xzf ${PACKAGE_NAME}.tar.gz"
    echo "3. 进入目录: cd ${PACKAGE_NAME}"
    echo "4. 设置API密钥: export DEEPSEEK_API_KEY=\"your-actual-api-key\""
    echo "5. 启动服务: ./start.sh"
    echo ""
}

# 运行主函数
main "$@"
