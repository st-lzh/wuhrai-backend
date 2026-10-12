# kubelet-wuhrai HTTP服务器 Docker镜像
# 基于多阶段构建，优化镜像大小和安全性

# 构建阶段
FROM golang:1.21-alpine AS builder

# 设置工作目录
WORKDIR /app

# 安装必要的系统依赖
RUN apk add --no-cache git ca-certificates tzdata

# 复制go mod文件
COPY go.mod go.sum ./

# 下载依赖
RUN go mod download

# 复制源代码
COPY . .

# 构建应用程序
# 使用静态链接和优化参数
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build \
    -ldflags='-w -s -extldflags "-static"' \
    -a -installsuffix cgo \
    -o kubelet-wuhrai-http \
    ./cmd/

# 运行阶段
FROM alpine:3.18

# 安装运行时依赖
RUN apk --no-cache add ca-certificates tzdata curl

# 创建非root用户
RUN addgroup -g 1001 -S kubelet && \
    adduser -u 1001 -S kubelet -G kubelet

# 设置工作目录
WORKDIR /app

# 从构建阶段复制二进制文件
COPY --from=builder /app/kubelet-wuhrai-http .

# 复制配置文件模板（如果存在）
COPY --from=builder /app/config/ ./config/ 2>/dev/null || true

# 创建必要的目录
RUN mkdir -p /app/logs /app/data && \
    chown -R kubelet:kubelet /app

# 切换到非root用户
USER kubelet

# 暴露端口
EXPOSE 2081

# 健康检查
HEALTHCHECK --interval=30s --timeout=10s --start-period=5s --retries=3 \
    CMD curl -f http://localhost:2081/api/health || exit 1

# 设置环境变量
ENV HTTP_PORT=2081
ENV LOG_LEVEL=2
ENV GIN_MODE=release

# 启动命令
CMD ["./kubelet-wuhrai-http", "--http-server", "--http-port", "2081", "-v=2"]
