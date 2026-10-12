/**
 * kubelet-wuhrai HTTP API 客户端
 * 用于替换SSH调用，直接与kubelet-wuhrai HTTP服务器通信
 */

// HTTP API请求接口
export interface HTTPQueryRequest {
  query: string
  isK8sMode?: boolean // 🔥 关键：添加K8s模式参数
  config?: {
    provider?: string
    model?: string
    apiKey?: string
    baseUrl?: string
    hostId?: string
    maxIterations?: number
    streamingOutput?: boolean
    isK8sMode?: boolean // 🔥 关键：config中也要包含
  }
}

// HTTP API响应接口 - 与后端QueryResponse结构匹配
export interface HTTPQueryResponse {
  sessionId: string
  success: boolean
  data?: string
  message?: string
  error?: string
  code?: string
  timestamp: string
  blocks?: Array<{
    type: string
    index: number
    text?: string
    description?: string
    result?: any
    color?: string
  }>
  metadata?: any
}

// 流式数据接口（保持与现有格式兼容）
export interface StreamData {
  type: 'text' | 'command' | 'output' | 'error' | 'done' | 'thinking' | 'connection'
  content: string
  timestamp: string
  metadata?: any
}

// 流式传输回调接口
export interface StreamCallbacks {
  onData: (data: StreamData) => void
  onError: (error: string) => void
  onComplete: () => void
}

// 健康检查响应接口
export interface HealthResponse {
  status: string
  timestamp: string
  service: string
  version: string
}

// HTTP API客户端配置
export interface HTTPApiClientConfig {
  baseUrl: string
  timeout?: number
  retryAttempts?: number
  retryDelay?: number
  maxRetryDelay?: number
  enableAutoReconnect?: boolean
  reconnectAttempts?: number
}

/**
 * kubelet-wuhrai HTTP API 客户端类
 */
export class HTTPApiClient {
  private config: HTTPApiClientConfig
  private defaultTimeout = 180000 // 180秒默认超时（增加60秒）
  private connectionState: 'connected' | 'disconnected' | 'reconnecting' = 'disconnected'
  private reconnectAttempt = 0
  private heartbeatInterval: NodeJS.Timeout | null = null
  private lastHeartbeat: number = 0
  private connectionStartTime: number = 0

  constructor(config: HTTPApiClientConfig) {
    this.config = {
      timeout: this.defaultTimeout,
      retryAttempts: 3,
      retryDelay: 2000, // 增加重试延迟到2秒
      maxRetryDelay: 60000, // 增加最大延迟到60秒
      enableAutoReconnect: true,
      reconnectAttempts: 8, // 增加重连尝试次数到8次
      ...config
    }
  }

  /**
   * 获取连接状态
   */
  getConnectionState(): string {
    return this.connectionState
  }

  /**
   * 启动心跳机制
   */
  private startHeartbeat(): void {
    this.stopHeartbeat() // 先停止现有的心跳

    this.heartbeatInterval = setInterval(async () => {
      try {
        const now = Date.now()
        // 每30秒发送一次心跳
        if (now - this.lastHeartbeat > 30000) {
          console.log('💓 发送心跳检查...')
          await this.health()
          this.lastHeartbeat = now
          console.log('💓 心跳正常')
        }
      } catch (error) {
        console.warn('💔 心跳检查失败:', error)
        this.connectionState = 'disconnected'
      }
    }, 30000) // 每30秒检查一次
  }

  /**
   * 停止心跳机制
   */
  private stopHeartbeat(): void {
    if (this.heartbeatInterval) {
      clearInterval(this.heartbeatInterval)
      this.heartbeatInterval = null
    }
  }

  /**
   * 获取连接统计信息
   */
  getConnectionStats(): {
    state: string
    uptime: number
    reconnectAttempts: number
    lastHeartbeat: number
  } {
    return {
      state: this.connectionState,
      uptime: this.connectionStartTime ? Date.now() - this.connectionStartTime : 0,
      reconnectAttempts: this.reconnectAttempt,
      lastHeartbeat: this.lastHeartbeat
    }
  }

  /**
   * 计算重连延迟（指数退避策略）
   */
  private calculateRetryDelay(attempt: number): number {
    const baseDelay = this.config.retryDelay || 1000
    const maxDelay = this.config.maxRetryDelay || 30000
    const delay = Math.min(baseDelay * Math.pow(2, attempt), maxDelay)
    // 添加随机抖动，避免雷群效应
    return delay + Math.random() * 1000
  }

  /**
   * 自动重连逻辑
   */
  private async attemptReconnect(callbacks: StreamCallbacks): Promise<boolean> {
    if (!this.config.enableAutoReconnect || this.reconnectAttempt >= (this.config.reconnectAttempts || 8)) {
      console.log('🚫 已达到最大重连次数或重连已禁用')
      this.stopHeartbeat()
      return false
    }

    this.connectionState = 'reconnecting'
    this.reconnectAttempt++

    const delay = this.calculateRetryDelay(this.reconnectAttempt - 1)
    console.log(`🔄 尝试重连 (${this.reconnectAttempt}/${this.config.reconnectAttempts}) - 延迟 ${Math.round(delay)}ms`)

    // 发送重连状态通知
    callbacks.onData({
      type: 'connection',
      content: `正在重连... (${this.reconnectAttempt}/${this.config.reconnectAttempts})`,
      timestamp: new Date().toISOString(),
      metadata: { reconnectAttempt: this.reconnectAttempt }
    })

    await new Promise(resolve => setTimeout(resolve, delay))

    try {
      // 先进行健康检查
      console.log('🔍 执行健康检查...')
      await this.health()
      console.log('✅ 重连成功')
      this.connectionState = 'connected'
      this.connectionStartTime = Date.now()
      this.lastHeartbeat = Date.now()
      this.reconnectAttempt = 0

      // 重连成功后启动心跳
      this.startHeartbeat()

      // 发送重连成功通知
      callbacks.onData({
        type: 'connection',
        content: '连接已恢复',
        timestamp: new Date().toISOString(),
        metadata: { reconnected: true }
      })

      return true
    } catch (error) {
      console.warn(`⚠️ 重连失败 (尝试 ${this.reconnectAttempt}):`, error)

      // 发送重连失败通知
      callbacks.onData({
        type: 'connection',
        content: `重连失败 (${this.reconnectAttempt}/${this.config.reconnectAttempts})`,
        timestamp: new Date().toISOString(),
        metadata: {
          reconnectAttempt: this.reconnectAttempt,
          error: error instanceof Error ? error.message : '未知错误'
        }
      })

      return false
    }
  }

  /**
   * 健康检查
   */
  async health(): Promise<HealthResponse> {
    const response = await this.makeRequest('/api/health', {
      method: 'GET'
    })

    if (!response.ok) {
      throw new Error(`健康检查失败: HTTP ${response.status}`)
    }

    this.connectionState = 'connected'
    return await response.json()
  }

  /**
   * 根据工具模式选择正确的API端点
   */
  private getQueryEndpoint(isK8sMode?: boolean): string {
    if (isK8sMode === true) {
      return '/api/k8s/query'  // K8s模式：强制使用kubectl工具
    } else if (isK8sMode === false) {
      return '/api/linux/query'  // Linux模式：强制使用bash工具
    } else {
      return '/api/query'  // 自动模式：使用所有工具
    }
  }

  /**
   * 根据工具模式选择正确的流式API端点
   */
  private getStreamEndpoint(isK8sMode?: boolean): string {
    if (isK8sMode === true) {
      return '/api/k8s/stream'  // K8s模式：强制使用kubectl工具
    } else if (isK8sMode === false) {
      return '/api/linux/stream'  // Linux模式：强制使用bash工具
    } else {
      return '/api/stream'  // 自动模式：使用所有工具
    }
  }

  /**
   * 非流式查询
   */
  async query(request: HTTPQueryRequest): Promise<HTTPQueryResponse> {
    // 🔥 根据工具模式选择正确的API端点
    const endpoint = this.getQueryEndpoint(request.isK8sMode || request.config?.isK8sMode)
    
    console.log('🔥 [HTTPApiClient] 选择API端点:', {
      isK8sMode: request.isK8sMode || request.config?.isK8sMode,
      endpoint,
      timestamp: new Date().toISOString()
    })

    const response = await this.makeRequest(endpoint, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json'
      },
      body: JSON.stringify(request)
    })

    if (!response.ok) {
      const errorData = await response.json().catch(() => ({ 
        error: `HTTP ${response.status}` 
      }))
      throw new Error(errorData.error || `请求失败: HTTP ${response.status}`)
    }

    return await response.json()
  }

  /**
   * 流式查询（支持自动重连）
   */
  async stream(request: HTTPQueryRequest, callbacks: StreamCallbacks): Promise<void> {
    const streamWithReconnect = async (attempt: number = 0): Promise<void> => {
      try {
        console.log('🌊 开始HTTP API流式调用')
        console.log('🔥 [HTTPApiClient] 关键参数检查:', {
          isK8sMode: request.isK8sMode,
          configIsK8sMode: request.config?.isK8sMode,
          query: request.query?.substring(0, 50) + '...',
          timestamp: new Date().toISOString()
        })
        this.connectionState = 'connected'

        // 🔥 根据工具模式选择正确的流式API端点
        const endpoint = this.getStreamEndpoint(request.isK8sMode || request.config?.isK8sMode)

        console.log('🔥 [HTTPApiClient] 选择流式API端点:', {
          isK8sMode: request.isK8sMode || request.config?.isK8sMode,
          endpoint,
          timestamp: new Date().toISOString()
        })

        const requestBody = {
          ...request,
          config: {
            ...request.config,
            streamingOutput: true,
            isK8sMode: request.isK8sMode || request.config?.isK8sMode // 🔥 确保isK8sMode传递
          }
        }

        console.log('🔧 [HTTPApiClient] 发送到kubelet-wuhrai的请求体:', {
          ...requestBody,
          config: {
            ...requestBody.config,
            apiKey: requestBody.config?.apiKey ? '[REDACTED]' : undefined
          }
        })

        const response = await this.makeRequest(endpoint, {
          method: 'POST',
          headers: {
            'Content-Type': 'application/json',
            'Accept': 'text/event-stream',
            'Cache-Control': 'no-cache'
          },
          body: JSON.stringify(requestBody)
        })

        if (!response.ok) {
          const errorData = await response.json().catch(() => ({
            error: `HTTP ${response.status}`
          }))
          throw new Error(errorData.error || `流式请求失败: HTTP ${response.status}`)
        }

        // 处理SSE流式响应
        await this.handleSSEStreamWithReconnect(response, callbacks, request)

      } catch (error) {
        console.error('❌ HTTP API流式调用失败:', {
          error: error instanceof Error ? error.message : '未知错误',
          attempt: attempt + 1,
          maxAttempts: this.config.reconnectAttempts || 8,
          connectionState: this.connectionState
        })

        this.stopHeartbeat()
        this.connectionState = 'disconnected'

        const errorMessage = error instanceof Error ? error.message : '未知错误'

        // 检查是否应该尝试重连
        if (this.shouldAttemptReconnect(errorMessage) && attempt < (this.config.reconnectAttempts || 8)) {
          console.log(`🔄 检测到连接问题，尝试重连... (尝试 ${attempt + 1}/${this.config.reconnectAttempts})`)

          const reconnectSuccess = await this.attemptReconnect(callbacks)
          if (reconnectSuccess) {
            // 重连成功，重新开始流式传输
            console.log('✅ 重连成功，重新开始流式传输')
            return streamWithReconnect(attempt + 1)
          } else {
            console.log('❌ 重连失败，继续尝试下一次重连')
          }
        } else {
          console.log('🚫 不再尝试重连:', {
            shouldReconnect: this.shouldAttemptReconnect(errorMessage),
            attemptExceeded: attempt >= (this.config.reconnectAttempts || 8),
            currentAttempt: attempt,
            maxAttempts: this.config.reconnectAttempts || 8
          })
        }

        // 重连失败或不需要重连，返回错误
        callbacks.onError(errorMessage)
      }
    }

    await streamWithReconnect()
  }
