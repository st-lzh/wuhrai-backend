# kubelet-wuhrai 工具模式选择解决方案

## 📋 问题分析

### 用户遇到的问题
1. **前端配置了"linux模式"，但系统仍执行"k8s模式"**
2. **系统总是尝试查找和执行kubectl命令**
3. **无法明确控制使用bash工具还是k8s工具**

### 根本原因
- 当前端没有明确设置 `isK8sMode` 参数时，系统默认使用所有工具（bash + kubectl）
- AI倾向于选择kubectl工具处理看起来像Kubernetes相关的查询
- 缺乏明确的工具模式控制机制

## ✅ 解决方案实现

### 1. 工具系统确认

项目确实存在两种主要工具：

- **bash工具** (`pkg/tools/bash_tool.go`) - 执行shell命令
- **kubectl工具** (`pkg/tools/kubectl_tool.go`) - 执行Kubernetes命令

### 2. 工具选择机制

已实现完整的工具选择逻辑 (`pkg/http/tool_selection.go`)：

```go
func (s *Server) selectToolsBasedOnMode(isK8sMode *bool) tools.Tools {
    if isK8sMode == nil {
        // 使用所有工具（默认行为）
        return allTools
    }
    
    if *isK8sMode {
        // K8s模式：只使用kubectl工具
        return kubectlTools
    } else {
        // Linux模式：只使用bash工具
        return bashTools
    }
}
```

### 3. HTTP API支持

API接口已支持模式参数：

```json
{
    "query": "查看磁盘使用情况",
    "isK8sMode": false,  // 明确指定Linux模式
    "config": {
        "isK8sMode": false  // 也可以在config中设置
    }
}
```

## 🚀 新增功能

### 1. 专门的API端点

为了彻底解决模式混淆问题，新增了专门的API端点：

#### Linux模式端点（强制使用bash工具）
- `POST /api/linux/query` - 非流式查询
- `POST /api/linux/stream` - 流式查询

#### K8s模式端点（强制使用kubectl工具）
- `POST /api/k8s/query` - 非流式查询
- `POST /api/k8s/stream` - 流式查询

#### 通用端点（支持模式参数）
- `POST /api/query` - 支持 `isK8sMode` 参数
- `POST /api/stream` - 支持 `isK8sMode` 参数

### 2. 强制模式设置

专门端点会强制设置正确的模式：

```go
// Linux模式处理器
func (s *Server) linuxQueryHandler(w http.ResponseWriter, r *http.Request) {
    // 强制设置为Linux模式
    linuxMode := false
    req.IsK8sMode = &linuxMode
    req.Config.IsK8sMode = &linuxMode
    
    // 调用处理逻辑
    s.processQueryRequest(w, r, &req)
}
```

### 3. 改进的日志输出

增强了工具选择的日志信息：

```
🔥 [工具选择] Linux模式 - 只允许bash工具
✅ 注册Linux工具: bash
❌ 跳过kubectl工具（Linux模式）
🔥 [工具选择] 最终选择的工具: [bash]
```

## 📖 使用指南

### 方案一：使用专门端点（推荐）

```javascript
// Linux模式 - 只使用bash工具
fetch('/api/linux/query', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
        query: "查看磁盘使用情况"
    })
});

// K8s模式 - 只使用kubectl工具
fetch('/api/k8s/query', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
        query: "获取所有pods"
    })
});
```

### 方案二：使用模式参数

```javascript
// 明确指定Linux模式
fetch('/api/query', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
        query: "查看磁盘使用情况",
        isK8sMode: false  // 明确设置为false
    })
});

// 明确指定K8s模式
fetch('/api/query', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
        query: "获取所有pods",
        isK8sMode: true   // 明确设置为true
    })
});
```

## 🧪 测试验证

### 1. 使用测试脚本

```bash
# 运行服务器
DEEPSEEK_API_KEY="your-key" ./kubelet-wuhrai --http-server -v=2

# 运行测试
./test-mode-endpoints.sh
```

### 2. 使用Web演示

打开 `web/demo.html` 在浏览器中测试不同模式。

### 3. 手动测试

```bash
# 测试Linux模式
curl -X POST http://127.0.0.1:2081/api/linux/query \
  -H "Content-Type: application/json" \
  -d '{"query": "查看当前目录"}'

# 测试K8s模式
curl -X POST http://127.0.0.1:2081/api/k8s/query \
  -H "Content-Type: application/json" \
  -d '{"query": "获取pods"}'
```

## 🔍 调试建议

### 1. 检查日志

启动服务器时使用 `-v=2` 参数查看详细的工具选择日志：

```bash
DEEPSEEK_API_KEY="your-key" ./kubelet-wuhrai --http-server -v=2
```

### 2. 关键日志信息

```
🔥 [工具选择] 模式检测: isK8sMode=false
🔥 [工具选择] Linux模式 - 只允许bash工具
🔥 [工具选择] 最终选择的工具: [bash]
```

### 3. 前端调试

确保前端发送的请求包含正确的参数：

```javascript
console.log('发送请求:', JSON.stringify(requestData, null, 2));
```

## 📊 总结

### ✅ 已解决的问题

1. **明确的工具模式控制** - 通过专门端点强制指定工具
2. **清晰的API设计** - 支持多种方式指定模式
3. **详细的日志输出** - 便于调试和验证
4. **完整的测试覆盖** - 提供测试脚本和Web演示

### 🎯 推荐使用方式

1. **优先使用专门端点** - `/api/linux/*` 和 `/api/k8s/*`
2. **明确设置模式参数** - 避免依赖默认行为
3. **检查服务器日志** - 确认工具选择是否正确
4. **使用测试工具** - 验证不同模式的行为

### 🔄 后续优化建议

1. **添加工具状态API** - 查询当前可用工具
2. **支持工具组合** - 允许自定义工具集合
3. **增强错误处理** - 提供更详细的错误信息
4. **性能优化** - 缓存工具选择结果
