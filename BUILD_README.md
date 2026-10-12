# kubelet-wuhrai 构建脚本说明

## 🚀 快速开始

本项目提供了三个构建脚本，满足不同的构建需求：

### 1. 快速构建 (推荐)
```bash
# 构建常用平台 (Linux + macOS)
./quick-build.sh

# 输出: quick-builds/ 目录
# 包含: 6个平台的构建包
# 时间: 2-5分钟
```

### 2. 全平台构建
```bash
# 构建所有支持的平台 (包括BSD系统)
./build-all-platforms.sh

# 输出: dist/ 目录
# 包含: 9个平台的完整构建包
# 时间: 10-20分钟
```

### 3. Linux发行版专用构建
```bash
# 构建27个Linux发行版优化包
./build-linux-distros.sh

# 输出: linux-dist/ 目录
# 包含: 27个Linux发行版的优化包
# 时间: 15-30分钟
```

## 📦 支持的平台

### 快速构建 (`quick-build.sh`)
- ✅ Linux AMD64
- ✅ Linux ARM64
- ✅ Linux i386
- ✅ Linux ARMv7
- ✅ macOS AMD64 (Intel)
- ✅ macOS ARM64 (Apple Silicon)

### 全平台构建 (`build-all-platforms.sh`)
- ✅ Linux (AMD64, ARM64, i386, ARMv7)
- ✅ macOS (AMD64, ARM64)
- ✅ FreeBSD AMD64
- ✅ OpenBSD AMD64
- ✅ NetBSD AMD64

### Linux发行版构建 (`build-linux-distros.sh`)
- ✅ **Ubuntu**: 20.04/22.04/24.04 (AMD64, ARM64, ARMv7, i386)
- ✅ **Debian**: 11/12 (AMD64, ARM64, ARMv7, i386)
- ✅ **CentOS**: 7/8 (AMD64, ARM64, i386)
- ✅ **RHEL**: 8/9 (AMD64, ARM64)
- ✅ **Fedora**: 38/39 (AMD64)
- ✅ **openSUSE**: Leap (AMD64)
- ✅ **Arch Linux**: (AMD64)
- ✅ **Alpine Linux**: (AMD64, ARM64, ARMv7)
- ✅ **Raspberry Pi OS**: (ARMv7)

## 🔧 环境要求

### 必需软件
- **Go 1.21+** (必需)
- **tar** (必需)
- **gzip** (必需)

### 系统要求
- **内存**: 2GB+ (推荐4GB+)
- **磁盘**: 5GB+ 可用空间
- **网络**: 需要访问Go模块代理

## 📋 使用示例

### 日常开发
```bash
# 快速构建测试
./quick-build.sh

# 测试构建结果
tar -tzf quick-builds/kubelet-wuhrai-linux-amd64-v2.0.0.tar.gz
```

### 正式发布
```bash
# 全平台构建
./build-all-platforms.sh

# 查看构建报告
cat dist/build-report.md

# 验证校验和
sha256sum -c dist/checksums.txt
```

### Linux服务器部署
```bash
# Linux发行版构建
./build-linux-distros.sh

# 查看支持的发行版
cat linux-dist/linux-build-report.md
```

## 📊 构建结果

每个构建包都包含：
- ✅ 可执行二进制文件
- ✅ 自动安装脚本
- ✅ 平台特定README
- ✅ 配置文件和示例
- ✅ 完整技术文档

## 🔍 故障排查

### 常见问题
1. **Go版本过低**: 升级到Go 1.21+
2. **磁盘空间不足**: 确保至少5GB可用空间
3. **网络连接问题**: 设置Go代理 `export GOPROXY=https://goproxy.cn,direct`
4. **权限问题**: 确保脚本有执行权限 `chmod +x *.sh`

### 获取帮助
- 查看详细指南: [docs/BUILD_SCRIPTS_GUIDE.md](docs/BUILD_SCRIPTS_GUIDE.md)
- 检查构建日志: 脚本会显示详细的构建过程
- 验证构建结果: 每个包都包含校验和

## 🎯 选择建议

| 场景 | 推荐脚本 | 原因 |
|------|----------|------|
| 日常开发测试 | `quick-build.sh` | 快速、覆盖主要平台 |
| 正式版本发布 | `build-all-platforms.sh` | 全平台支持、完整功能 |
| Linux服务器部署 | `build-linux-distros.sh` | 发行版优化、包管理器适配 |
| CI/CD集成 | `quick-build.sh` | 速度快、资源消耗少 |

## 📈 性能对比

| 脚本 | 平台数 | 构建时间 | 包大小 | 内存使用 |
|------|--------|----------|--------|----------|
| quick-build.sh | 6个 | 2-5分钟 | ~10MB | 低 |
| build-all-platforms.sh | 9个 | 10-20分钟 | ~20MB | 中等 |
| build-linux-distros.sh | 27个 | 15-30分钟 | ~20MB | 高 |

---

**选择合适的构建脚本，让你的kubelet-wuhrai项目构建更高效！** 🚀

详细使用指南请查看: [docs/BUILD_SCRIPTS_GUIDE.md](docs/BUILD_SCRIPTS_GUIDE.md)
