# kubelet-wuhrai 构建脚本使用指南

## 📋 概述

本项目提供了三个不同级别的构建脚本，满足不同的构建需求：

1. **`quick-build.sh`** - 快速构建常用平台
2. **`build-all-platforms.sh`** - 全平台构建（包含macOS、BSD等）
3. **`build-linux-distros.sh`** - Linux发行版专用构建

## 🚀 构建脚本详情

### 1. 快速构建脚本 (`quick-build.sh`)

**适用场景**: 日常开发、快速测试
**构建时间**: ~2-5分钟
**输出目录**: `quick-builds/`

**支持平台**:
- Linux AMD64
- Linux ARM64  
- Linux i386
- Linux ARMv7
- macOS AMD64
- macOS ARM64

**使用方法**:
```bash
# 快速构建
./quick-build.sh

# 查看结果
ls -la quick-builds/
```

**输出格式**:
```
quick-builds/
├── kubelet-wuhrai-linux-amd64-v2.0.0.tar.gz
├── kubelet-wuhrai-linux-arm64-v2.0.0.tar.gz
├── kubelet-wuhrai-linux-i386-v2.0.0.tar.gz
├── kubelet-wuhrai-linux-armv7-v2.0.0.tar.gz
├── kubelet-wuhrai-darwin-amd64-v2.0.0.tar.gz
└── kubelet-wuhrai-darwin-arm64-v2.0.0.tar.gz
```

### 2. 全平台构建脚本 (`build-all-platforms.sh`)

**适用场景**: 正式发布、全平台支持
**构建时间**: ~10-20分钟
**输出目录**: `dist/`

**支持平台**:
- Linux (AMD64, ARM64, i386, ARMv7)
- macOS (AMD64, ARM64)
- FreeBSD (AMD64)
- OpenBSD (AMD64)
- NetBSD (AMD64)

**特色功能**:
- ✅ 完整的安装脚本
- ✅ 平台特定的README
- ✅ 配置文件和文档
- ✅ SHA256校验和
- ✅ 构建报告生成

**使用方法**:
```bash
# 全平台构建
./build-all-platforms.sh

# 查看构建报告
cat dist/build-report.md

# 验证校验和
cat dist/checksums.txt
```

**输出结构**:
```
dist/
├── kubelet-wuhrai-linux-amd64-v2.0.0.tar.gz
├── kubelet-wuhrai-darwin-arm64-v2.0.0.tar.gz
├── kubelet-wuhrai-freebsd-amd64-v2.0.0.tar.gz
├── checksums.txt
└── build-report.md
```

### 3. Linux发行版专用构建脚本 (`build-linux-distros.sh`)

**适用场景**: Linux服务器部署、发行版优化
**构建时间**: ~15-30分钟
**输出目录**: `linux-dist/`

**支持发行版** (共27个):

#### x86_64架构 (14个)
- Ubuntu 20.04/22.04/24.04 LTS
- Debian 11/12
- CentOS 7/8
- RHEL 8/9
- Fedora 38/39
- openSUSE Leap
- Arch Linux
- Alpine Linux

#### ARM64架构 (7个)
- Ubuntu 20.04/22.04 ARM64
- Debian 11/12 ARM64
- CentOS 8 ARM64
- RHEL 9 ARM64
- Alpine Linux ARM64

#### ARMv7架构 (4个)
- Raspberry Pi OS
- Ubuntu 20.04 ARMv7
- Debian 11 ARMv7
- Alpine Linux ARMv7

#### i386架构 (3个)
- Ubuntu 20.04 i386
- Debian 11 i386
- CentOS 7 i386

**特色功能**:
- ✅ 发行版特定的安装脚本
- ✅ 包管理器适配 (apt/yum/dnf/apk/pacman/zypper)
- ✅ 服务管理器支持 (systemd/OpenRC)
- ✅ SELinux兼容性
- ✅ 架构优化

**使用方法**:
```bash
# Linux发行版构建
./build-linux-distros.sh

# 查看Linux构建报告
cat linux-dist/linux-build-report.md
```

## 📦 构建包内容

每个构建包都包含以下内容：

```
kubelet-wuhrai-<platform>-v2.0.0/
├── kubelet-wuhrai              # 主程序二进制文件
├── install.sh                  # 自动安装脚本
├── README.md                   # 平台特定说明
├── config/                     # 配置文件目录
│   ├── custom-tools.yaml      # 自定义工具配置
│   └── mcp-config.yaml         # MCP协议配置
├── examples/                   # 使用示例
│   ├── basic-usage.sh          # 基本使用示例
│   └── custom-tools.yaml       # 工具配置示例
└── docs/                       # 完整文档
    ├── USAGE.md                # 使用指南
    ├── AGENT_MODE_GUIDE.md     # Agent模式指南
    └── ...                     # 其他技术文档
```

## 🔧 构建环境要求

### 系统要求
- **操作系统**: Linux, macOS, FreeBSD, OpenBSD, NetBSD
- **架构**: x86_64, ARM64, i386, ARMv7
- **内存**: 2GB+ (推荐4GB+)
- **磁盘**: 5GB+ 可用空间

### 软件依赖
- **Go**: 1.21+ (必需)
- **Git**: 任意版本 (推荐)
- **tar**: 用于打包 (必需)
- **gzip**: 用于压缩 (必需)
- **sha256sum**: 用于校验和 (可选)

### 网络要求
- 需要访问Go模块代理 (proxy.golang.org)
- 需要下载Go依赖包

## 📊 构建性能对比

| 脚本 | 平台数量 | 构建时间 | 包大小 | 适用场景 |
|------|----------|----------|--------|----------|
| quick-build.sh | 6个 | 2-5分钟 | ~20MB/包 | 开发测试 |
| build-all-platforms.sh | 9个 | 10-20分钟 | ~20MB/包 | 正式发布 |
| build-linux-distros.sh | 27个 | 15-30分钟 | ~20MB/包 | Linux部署 |

## 🎯 使用建议

### 开发阶段
```bash
# 快速构建测试
./quick-build.sh

# 测试特定平台
GOOS=linux GOARCH=amd64 go build -o kubelet-wuhrai-test ./cmd/
```

### 测试阶段
```bash
# 构建主要平台
./build-all-platforms.sh

# 验证构建结果
for file in dist/*.tar.gz; do
    echo "Testing $file..."
    tar -tzf "$file" | head -5
done
```

### 发布阶段
```bash
# 构建所有Linux发行版
./build-linux-distros.sh

# 生成发布说明
cat linux-dist/linux-build-report.md

# 验证校验和
sha256sum -c linux-dist/checksums.txt
```

## 🔍 故障排查

### 常见问题

#### 1. Go版本过低
```bash
# 错误信息
go: module requires Go 1.21

# 解决方案
# 升级Go到1.21+版本
```

#### 2. 磁盘空间不足
```bash
# 错误信息
no space left on device

# 解决方案
# 清理磁盘空间，至少保留5GB
df -h
```

#### 3. 网络连接问题
```bash
# 错误信息
dial tcp: i/o timeout

# 解决方案
# 设置Go代理
export GOPROXY=https://goproxy.cn,direct
```

#### 4. 权限问题
```bash
# 错误信息
permission denied

# 解决方案
chmod +x build-*.sh
```

### 调试模式

启用详细输出：
```bash
# 设置调试模式
set -x

# 运行构建脚本
./build-all-platforms.sh

# 关闭调试模式
set +x
```

## 📋 最佳实践

### 1. 构建前检查
```bash
# 检查Go版本
go version

# 检查磁盘空间
df -h .

# 检查网络连接
curl -I https://proxy.golang.org

# 清理旧构建
rm -rf builds/ dist/ linux-dist/ quick-builds/
```

### 2. 并行构建
```bash
# 使用并行构建加速
export GOMAXPROCS=$(nproc)

# 启用Go模块缓存
export GOCACHE=$HOME/.cache/go-build
```

### 3. 构建验证
```bash
# 验证二进制文件
for file in dist/*.tar.gz; do
    echo "Verifying $file..."
    tar -xzf "$file" -O "*/kubelet-wuhrai" | file -
done

# 测试基本功能
./kubelet-wuhrai --help
```

## 🎉 总结

通过这三个构建脚本，你可以：

- ✅ **快速开发**: 使用 `quick-build.sh` 进行日常开发
- ✅ **全平台发布**: 使用 `build-all-platforms.sh` 支持多平台
- ✅ **Linux优化**: 使用 `build-linux-distros.sh` 针对Linux发行版优化
- ✅ **自动化部署**: 所有脚本都支持CI/CD集成
- ✅ **质量保证**: 内置校验和验证和构建报告

选择合适的构建脚本，让你的kubelet-wuhrai项目构建更高效！🚀
