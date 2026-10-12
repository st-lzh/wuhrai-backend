# kubelet-wuhrai HTTP服务器部署指南

## 📋 概述

kubelet-wuhrai HTTP服务器提供标准化的RESTful API接口，支持完整的Agent模式和流式传输功能。本指南将帮助您在生产环境中部署和配置服务。

## 🎯 部署策略

### 为什么不使用容器化？

kubelet-wuhrai的核心功能是执行主机命令，包括：
- **kubectl命令** - 管理Kubernetes集群
- **Linux系统命令** - 如ls、cat、ps、top、systemctl等
- **文件系统访问** - 读写主机文件
- **系统监控** - 获取系统状态信息

如果完全容器化，这些功能都无法正常工作。因此我们采用**主机部署模式**。

### 推荐部署架构

```
┌─────────────────┐    ┌─────────────────┐    ┌─────────────────┐
│   前端应用       │    │  Nginx反向代理   │    │  kubelet-wuhrai │
│  (可容器化)      │────│  (可容器化)      │────│   HTTP服务器     │
│                 │    │                 │    │   (主机部署)     │
└─────────────────┘    └─────────────────┘    └─────────────────┘
                                                       │
                                               ┌───────┴───────┐
                                               │               │
                                         ┌─────────┐   ┌─────────┐
                                         │ kubectl │   │ Linux   │
                                         │ 命令    │   │ 系统命令 │
                                         └─────────┘   └─────────┘
```

## 🚀 快速部署

### 1. 系统要求

- **操作系统**: Linux (Ubuntu 18.04+, CentOS 7+, RHEL 7+)
- **架构**: x86_64 或 aarch64
- **内存**: 最少512MB，推荐1GB+
- **磁盘**: 最少1GB可用空间
- **网络**: 端口2081可访问
- **权限**: root权限（用于安装和配置系统服务）

### 2. 依赖检查

```bash
# 检查必要命令
command -v curl >/dev/null 2>&1 || echo "需要安装curl"
command -v systemctl >/dev/null 2>&1 || echo "需要systemd支持"

# 检查端口占用
netstat -tlnp | grep :2081 && echo "端口2081已被占用"

# 检查防火墙
ufw status || firewall-cmd --list-ports || echo "请检查防火墙配置"
```

### 3. 一键安装

```bash
# 1. 下载或构建二进制文件
cd /path/to/kubelet-wuhrai
./scripts/build.sh

# 2. 运行安装脚本
sudo ./scripts/install.sh

# 3. 配置API密钥
sudo cp /opt/kubelet-wuhrai/config/environment.template /opt/kubelet-wuhrai/config/environment
sudo nano /opt/kubelet-wuhrai/config/environment

# 4. 启动服务
sudo systemctl enable --now kubelet-wuhrai-http

# 5. 验证安装
curl http://localhost:2081/api/health
```

## ⚙️ 详细配置

### 环境变量配置

编辑 `/opt/kubelet-wuhrai/config/environment` 文件：

```bash
# DeepSeek配置
DEEPSEEK_API_KEY=sk-your-deepseek-api-key

# OpenAI配置
OPENAI_API_KEY=sk-your-openai-api-key
OPENAI_BASE_URL=https://api.openai.com/v1

# 通义千问配置
QWEN_API_KEY=your-qwen-api-key

# Gemini配置
GEMINI_API_KEY=your-gemini-api-key

# Kubernetes配置
KUBECONFIG=/opt/kubelet-wuhrai/.kube/config

# 服务配置
HTTP_PORT=2081
LOG_LEVEL=2
```

### 服务配置文件

编辑 `/opt/kubelet-wuhrai/config/config.yaml`：

```yaml
http:
  port: 2081
  host: "0.0.0.0"
  timeout: 300s
  cors:
    enabled: true
    origins: ["*"]
    methods: ["GET", "POST", "OPTIONS"]
    headers: ["Content-Type", "Authorization", "X-Requested-With"]

logging:
  level: 2
  format: "json"
  output: "/opt/kubelet-wuhrai/logs/kubelet-wuhrai.log"

agent:
  max_iterations: 20
  streaming_output: true
  skip_permissions: false
```

### Kubernetes配置

如果需要访问Kubernetes集群：

```bash
# 复制kubeconfig文件
sudo mkdir -p /opt/kubelet-wuhrai/.kube
sudo cp ~/.kube/config /opt/kubelet-wuhrai/.kube/config
sudo chown kubelet-wuhrai:kubelet-wuhrai /opt/kubelet-wuhrai/.kube/config
sudo chmod 600 /opt/kubelet-wuhrai/.kube/config
```

## 🔧 服务管理

### 使用systemctl命令

```bash
# 启动服务
sudo systemctl start kubelet-wuhrai-http

# 停止服务
sudo systemctl stop kubelet-wuhrai-http

# 重启服务
sudo systemctl restart kubelet-wuhrai-http

# 查看状态
sudo systemctl status kubelet-wuhrai-http

# 查看日志
sudo journalctl -u kubelet-wuhrai-http -f

# 启用开机自启
sudo systemctl enable kubelet-wuhrai-http

# 禁用开机自启
sudo systemctl disable kubelet-wuhrai-http
```

### 使用管理脚本

```bash
# 启动服务
sudo /opt/kubelet-wuhrai/scripts/manage.sh start

# 查看状态
sudo /opt/kubelet-wuhrai/scripts/manage.sh status

# 查看日志
sudo /opt/kubelet-wuhrai/scripts/manage.sh logs -f

# 健康检查
sudo /opt/kubelet-wuhrai/scripts/manage.sh health

# 测试API
sudo /opt/kubelet-wuhrai/scripts/manage.sh test
```

## 🔒 安全配置

### 防火墙配置

```bash
# UFW (Ubuntu)
sudo ufw allow 2081/tcp

# firewalld (CentOS/RHEL)
sudo firewall-cmd --permanent --add-port=2081/tcp
sudo firewall-cmd --reload

# iptables
sudo iptables -A INPUT -p tcp --dport 2081 -j ACCEPT
```

### SSL/TLS配置

使用Nginx反向代理实现HTTPS：

```nginx
server {
    listen 443 ssl http2;
    server_name your-domain.com;

    ssl_certificate /path/to/cert.pem;
    ssl_certificate_key /path/to/key.pem;

    location /api/ {
        proxy_pass http://localhost:2081;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        
        # SSE支持
        proxy_buffering off;
        proxy_cache off;
        proxy_set_header Connection '';
        proxy_http_version 1.1;
    }
}
```

### 访问控制

在Nginx中配置IP白名单：

```nginx
location /api/ {
    allow 192.168.1.0/24;
    allow 10.0.0.0/8;
    deny all;
    
    proxy_pass http://localhost:2081;
    # ... 其他配置
}
```

## 📊 监控和日志

### 日志配置

日志文件位置：
- **应用日志**: `/opt/kubelet-wuhrai/logs/kubelet-wuhrai.log`
- **系统日志**: `journalctl -u kubelet-wuhrai-http`

日志轮转配置 `/etc/logrotate.d/kubelet-wuhrai`：

```
/opt/kubelet-wuhrai/logs/*.log {
    daily
    missingok
    rotate 30
    compress
    delaycompress
    notifempty
    create 644 kubelet-wuhrai kubelet-wuhrai
    postrotate
        systemctl reload kubelet-wuhrai-http
    endscript
}
```

### 监控指标

健康检查端点：
- **URL**: `http://localhost:2081/api/health`
- **响应**: JSON格式的健康状态信息

版本信息端点：
- **URL**: `http://localhost:2081/api/version`
- **响应**: 版本、构建信息等

### 性能监控

```bash
# 查看进程资源使用
ps aux | grep kubelet-wuhrai-http

# 查看端口连接
netstat -tlnp | grep :2081

# 查看系统资源
top -p $(pgrep kubelet-wuhrai-http)
```

## 🔄 升级和维护

### 升级流程

```bash
# 1. 备份配置
sudo cp -r /opt/kubelet-wuhrai/config /tmp/kubelet-wuhrai-backup

# 2. 停止服务
sudo systemctl stop kubelet-wuhrai-http

# 3. 备份二进制文件
sudo cp /opt/kubelet-wuhrai/bin/kubelet-wuhrai-http /tmp/kubelet-wuhrai-http.backup

# 4. 替换新版本
sudo cp kubelet-wuhrai-http /opt/kubelet-wuhrai/bin/
sudo chown kubelet-wuhrai:kubelet-wuhrai /opt/kubelet-wuhrai/bin/kubelet-wuhrai-http
sudo chmod +x /opt/kubelet-wuhrai/bin/kubelet-wuhrai-http

# 5. 启动服务
sudo systemctl start kubelet-wuhrai-http

# 6. 验证升级
curl http://localhost:2081/api/version
```

### 回滚流程

```bash
# 1. 停止服务
sudo systemctl stop kubelet-wuhrai-http

# 2. 恢复备份
sudo cp /tmp/kubelet-wuhrai-http.backup /opt/kubelet-wuhrai/bin/kubelet-wuhrai-http

# 3. 启动服务
sudo systemctl start kubelet-wuhrai-http
```

## 🚨 故障排除

### 常见问题

1. **服务启动失败**
   ```bash
   # 查看详细错误
   sudo journalctl -u kubelet-wuhrai-http -n 50
   
   # 检查配置文件
   sudo /opt/kubelet-wuhrai/bin/kubelet-wuhrai-http --help
   ```

2. **端口占用**
   ```bash
   # 查找占用进程
   sudo netstat -tlnp | grep :2081
   sudo lsof -i :2081
   ```

3. **权限问题**
   ```bash
   # 检查文件权限
   ls -la /opt/kubelet-wuhrai/
   
   # 修复权限
   sudo chown -R kubelet-wuhrai:kubelet-wuhrai /opt/kubelet-wuhrai/
   ```

4. **API连接失败**
   ```bash
   # 测试本地连接
   curl -v http://localhost:2081/api/health
   
   # 检查防火墙
   sudo ufw status
   sudo iptables -L
   ```

### 完全卸载

```bash
# 运行卸载脚本
sudo ./scripts/uninstall.sh

# 手动清理（如果需要）
sudo rm -rf /opt/kubelet-wuhrai
sudo userdel kubelet-wuhrai
sudo rm -f /etc/systemd/system/kubelet-wuhrai-http.service
sudo systemctl daemon-reload
```

## 📞 支持

如果遇到问题，请：
1. 查看日志文件
2. 运行健康检查
3. 检查配置文件
4. 参考故障排除指南

---

*部署指南版本: 1.0*  
*最后更新: 2024年12月*
