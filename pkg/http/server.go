// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     https://github.com/st-lzh/kubelet-wuhrai/blob/main/LICENSE
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package http

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/gorilla/mux"
	"github.com/st-lzh/kubelet-wuhrai/gollm"
	"github.com/st-lzh/kubelet-wuhrai/pkg/hosts"
	"github.com/st-lzh/kubelet-wuhrai/pkg/improve"
	"github.com/st-lzh/kubelet-wuhrai/pkg/journal"
	"github.com/st-lzh/kubelet-wuhrai/pkg/lark"
	"github.com/st-lzh/kubelet-wuhrai/pkg/memory"
	"github.com/st-lzh/kubelet-wuhrai/pkg/metrics"
	"github.com/st-lzh/kubelet-wuhrai/pkg/network"
	"github.com/st-lzh/kubelet-wuhrai/pkg/scheduler"
	"github.com/st-lzh/kubelet-wuhrai/pkg/ssh"
	"github.com/st-lzh/kubelet-wuhrai/pkg/tools"
	"github.com/st-lzh/kubelet-wuhrai/pkg/ui"
	"github.com/st-lzh/kubelet-wuhrai/pkg/weixin"
	"k8s.io/klog/v2"
)

// ServerConfig holds the configuration for the HTTP server
type ServerConfig struct {
	Host    string
	Port    int
	Timeout time.Duration
	CORS    CORSConfig
	// TLSCertFile + TLSKeyFile 同时设置才启用 HTTPS；
	// 否则进程裸 HTTP，TLS 由前置反向代理（如 Nginx）终止。
	TLSCertFile string
	TLSKeyFile  string
}

// CORSConfig holds CORS configuration
type CORSConfig struct {
	AllowedOrigins []string
	AllowedMethods []string
	AllowedHeaders []string
}

// AgentConfig holds the configuration for the Agent system
type AgentConfig struct {
	LLMClient          gollm.Client
	Model              string
	MaxIterations      int
	KubeConfigPath     string
	SkipPermissions    bool
	EnableToolUseShim  bool
	StreamingOutput    bool
	MCPClientEnabled   bool
	PromptTemplateFile string
	ExtraPromptPaths   []string
	RemoveWorkDir      bool
	Tools              tools.Tools
	Recorder           journal.Recorder
	LarkConfig         *lark.LarkConfig     // 飞书机器人配置（nil=不启用）
	WeixinConfig       *weixin.WeixinConfig // 微信机器人配置（nil=不启用）
	HostsFile          string               // 主机清单文件路径
	SkillsDir          string               // 技能目录路径
	SkillsSource       string               // 技能来源 URI（file:// 或 git+xxx://），优先级高于 SkillsDir
	SkillsCacheDir     string               // git 模式 skill 仓库本地缓存根目录
	MemoryDir          string               // 记忆系统目录路径
	CronFile           string               // 定时任务配置文件路径
	NetworkDir         string               // 网络设备资产、变更、快照与审计的持久化目录
	AuthConfig         *AuthConfig          // HTTP 鉴权配置（nil=不启用）
	RateLimitConfig    *RateLimitConfig     // HTTP 限流配置（nil=不启用）
	// SkillDiscoveryMode 启用后，每个 skill 不会作为顶层 LLM tool 注册，
	// 改为只暴露 list_skills + invoke_skill 两个元工具；规避 skill 数量
	// 增长导致的 system prompt 膨胀。
	SkillDiscoveryMode bool

	// LarkApprovalConfig 启用 Lark 异步审批 webhook：审批请求会实时推送到指定群聊，
	// 用户点击卡片按钮跳转到 ApprovalCallbackBase + token 完成响应。
	// nil = 不启用（仅 CLI / SSE 通道）。
	LarkApprovalConfig *LarkApprovalConfig
}

// LarkApprovalConfig 描述 Lark 异步审批所需的最小配置。
type LarkApprovalConfig struct {
	// ChatID 是审批卡片要推送到的 Lark 群聊 / 用户。
	ChatID string
	// CallbackBaseURL 是面向 Lark 用户可访问的 base URL，例如
	// https://ops.example.com。卡片按钮会拼成 <base>/api/approvals/lark/respond?...
	CallbackBaseURL string
	// SharedToken 是回调 URL 的访问凭据；Lark 用户点按钮自带这个 token。
	// 必须为 32+ 字符的随机字符串，泄露相当于审批权限被绕过。
	SharedToken string
}

// Server represents the HTTP server instance
type Server struct {
	config         *ServerConfig
	agentConfig    *AgentConfig
	httpServer     *http.Server
	router         *mux.Router
	sshPool        *ssh.Pool            // SSH 连接池（全局共享）
	larkClient     *lark.Client         // 飞书机器人客户端（nil=未启用）
	weixinClient   *weixin.Client       // 微信机器人客户端（nil=未启用）
	scheduler      *scheduler.Scheduler // 定时调度器（nil=未启用）
	hostInventory  *hosts.Inventory     // 主机清单（nil=未配置）
	memoryManager  *memory.Manager      // 记忆系统（nil=未配置）
	networkService *network.Service     // 网络设备管理与确定性 CLI 执行（nil=初始化失败）
	fileSkills     []tools.SkillConfig  // 从文件加载的技能配置
	fileSkillsMu   sync.RWMutex         // 保护 fileSkills 在 Web 编辑器写入时不被并发读到中间态
	// skillRegistry 在 SkillDiscoveryMode 启用时持有所有 skill 的 SkillTool 实例；
	// 元工具 list_skills/invoke_skill 通过它路由调用。直注册模式下保持 nil。
	skillRegistry *tools.SkillRegistry
	// self-improving Lesson Loop（可选）：nil 表示该 server 未启用。
	improveCapturer     *improve.Capturer
	improveLessons      *improve.LessonStore
	improveRecallTopK   int
	improveProposedFile string                        // ~/.../improve/proposed.json
	improvePatchesDir   string                        // ~/.../improve/skill_patches
	improveBaseDir      string                        // ~/.../improve  —— Phase 1 管理 API 用
	improveAutoReflect  *improve.AutoReflectScheduler // 可选；nil 表示未启用自动反思
}

// SetImproveAutoReflectScheduler 挂载自动定时反思调度器。
// nil 允许（视作禁用）；GET /api/v1/improve/reflect/status 会返回 enabled=false。
func (s *Server) SetImproveAutoReflectScheduler(sched *improve.AutoReflectScheduler) {
	s.improveAutoReflect = sched
}

// LarkClient 返回 server 持有的 lark.Client（飞书机器人客户端）；未启用时返回 nil。
// 供 main.go 在所有组件就绪后做 auto-reflect → 飞书通知的后期接线。
func (s *Server) LarkClient() *lark.Client {
	return s.larkClient
}

// ImproveAutoReflect 返回 server 持有的 auto-reflect scheduler；未启用时返回 nil。
// 供 main.go 在 lark client 就绪后调 SetOnNewProposals 替换回调。
func (s *Server) ImproveAutoReflect() *improve.AutoReflectScheduler {
	return s.improveAutoReflect
}

// SetImprovePipeline 把 self-improving pipeline 挂上来。
// 必须在 Start 之前调用；nil/空字段允许（视作未启用）。
// 调用方应该已经做过 cap.SetLessonStore(lessons) 完成"失败自动转 lesson"闭环。
//
// baseDir 是 improve 根目录（如 ~/.kubelet-wuhrai/improve），用于派生：
//   - proposed.json（C 阶段提案队列）
//   - skill_patches/（D 阶段补丁提案）
//
// 空字符串时管理 API 会拒绝相关写操作（read 仍可走外部目录）。
func (s *Server) SetImprovePipeline(cap *improve.Capturer, lessons *improve.LessonStore, topK int, baseDir string) {
	s.improveCapturer = cap
	s.improveLessons = lessons
	if topK <= 0 {
		topK = 5
	}
	s.improveRecallTopK = topK
	if baseDir != "" {
		s.improveBaseDir = baseDir
		s.improveProposedFile = baseDir + "/proposed.json"
		s.improvePatchesDir = baseDir + "/skill_patches"
	}
}

// NewServer creates a new HTTP server instance
func NewServer(config *ServerConfig, agentConfig *AgentConfig) *Server {
	router := mux.NewRouter()

	server := &Server{
		config:      config,
		agentConfig: agentConfig, // Can be nil for basic functionality
		router:      router,
		httpServer: &http.Server{
			Addr:         fmt.Sprintf("%s:%d", config.Host, config.Port),
			Handler:      router,
			ReadTimeout:  config.Timeout,
			WriteTimeout: config.Timeout,
			IdleTimeout:  config.Timeout * 2,
		},
	}

	// Setup middleware
	server.setupMiddleware()

	// Setup routes
	server.setupRoutes()

	// 初始化 SSH 连接池
	server.sshPool = ssh.NewPool(ssh.DefaultPoolConfig())
	klog.V(2).Info("[Server] SSH 连接池已初始化")

	// 网络设备资产和执行记录始终持久化。显式 --network-dir 优先，未设置时使用用户目录。
	networkDir := ""
	if agentConfig != nil {
		networkDir = agentConfig.NetworkDir
	}
	if networkDir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			networkDir = home + "/.kubelet-wuhrai/network"
		}
	}
	if networkDir != "" {
		networkService, err := network.NewService(networkDir, server.sshPool)
		if err != nil {
			klog.Errorf("[Network] 网络服务初始化失败: %v", err)
		} else {
			server.networkService = networkService
			klog.Infof("[Network] 网络服务已启用，持久化目录=%s", networkDir)
		}
	}

	// 加载主机清单
	if agentConfig != nil && agentConfig.HostsFile != "" {
		inv, err := hosts.LoadFromFile(agentConfig.HostsFile)
		if err != nil {
			klog.Warningf("[Server] 主机清单加载失败: %v", err)
		} else {
			server.hostInventory = inv
			klog.Infof("[Server] 主机清单已加载: %d 台主机", len(inv.AllHosts()))
		}
	}

	// 加载文件技能：优先 SkillsSource（支持 git+xxx 自动 clone/pull），回退到 SkillsDir。
	if agentConfig != nil {
		skillsDir := agentConfig.SkillsDir
		if agentConfig.SkillsSource != "" {
			src, err := tools.ResolveSkillSource(agentConfig.SkillsSource, agentConfig.SkillsCacheDir)
			if err != nil {
				klog.Warningf("[Server] 技能来源解析失败 (source=%s): %v", agentConfig.SkillsSource, err)
			} else if src != nil {
				skillsDir = src.LocalDir
				if src.IsGit {
					klog.Infof("[Server] git skill 源已就绪 ref=%s 目录=%s", src.Ref, src.LocalDir)
				}
			}
		}
		if skillsDir != "" {
			skills, err := tools.LoadSkillsFromDir(skillsDir)
			if err != nil {
				klog.Warningf("[Server] 技能目录加载失败: %v", err)
			} else {
				server.fileSkills = skills
				klog.Infof("[Server] 已加载 %d 个文件技能 (dir=%s)", len(skills), skillsDir)
			}
		}
	}

	// 在 SkillDiscoveryMode 下预构建共享 SkillRegistry：把内置 + 文件 skill 都放进去，
	// 后续每个会话只注册 list_skills + invoke_skill 两个元工具，避免 prompt 膨胀。
	if agentConfig != nil && agentConfig.SkillDiscoveryMode {
		registry := tools.NewSkillRegistry()
		registry.AddConfigs(tools.BuiltinSkills, func(name string, err error) {
			klog.Warningf("[Server] discovery 模式：内置 skill %s 构造失败: %v", name, err)
		})
		if len(server.fileSkills) > 0 {
			registry.AddConfigs(server.fileSkills, func(name string, err error) {
				klog.Warningf("[Server] discovery 模式：文件 skill %s 构造失败: %v", name, err)
			})
		}
		server.skillRegistry = registry
		klog.Infof("[Server] SkillDiscoveryMode 已启用，registry 共 %d 个 skill", registry.Len())
	}

	// 初始化记忆系统
	if agentConfig != nil && agentConfig.MemoryDir != "" {
		mgr, err := memory.NewManager(agentConfig.MemoryDir)
		if err != nil {
			klog.Warningf("[Server] 记忆系统初始化失败: %v", err)
		} else {
			server.memoryManager = mgr
			klog.Infof("[Server] 记忆系统已初始化: %s", agentConfig.MemoryDir)
		}
	}

	// 初始化飞书机器人客户端
	if agentConfig != nil && agentConfig.LarkConfig != nil {
		larkClient, err := server.initLarkClient()
		if err != nil {
			klog.Warningf("🤖 [Lark] 飞书机器人初始化失败（将继续启动）: %v", err)
		} else {
			server.larkClient = larkClient
			// 注入主机清单到飞书客户端
			if server.hostInventory != nil {
				larkClient.SetHostInventory(server.hostInventory)
				klog.V(2).Info("🤖 [Lark] 主机清单已注入飞书客户端")
			}
			// 注册飞书 webhook 路由
			api := server.router.PathPrefix("/api").Subrouter()
			api.Handle("/lark/webhook", larkClient.GetEventHandler()).Methods("POST")
			api.HandleFunc("/lark/webhook", server.optionsHandler).Methods("OPTIONS")
			klog.Info("🤖 [Lark] 飞书机器人已启用，webhook: /api/lark/webhook")

			// 初始化定时调度器（依赖飞书客户端）
			server.initScheduler()

			// 异步审批 webhook（依赖 lark client）
			server.registerLarkApproval()
		}
	}

	// 初始化微信机器人客户端
	if agentConfig != nil && agentConfig.WeixinConfig != nil {
		wxClient, err := server.initWeixinClient()
		if err != nil {
			klog.Warningf("📱 [WeChat] 微信机器人初始化失败（将继续启动）: %v", err)
		} else {
			server.weixinClient = wxClient
			// 注入主机清单到微信客户端
			if server.hostInventory != nil {
				wxClient.SetHostInventory(server.hostInventory)
				klog.V(2).Info("📱 [WeChat] 主机清单已注入微信客户端")
			}
			// 启动长轮询
			wxClient.Start()
			klog.Info("📱 [WeChat] 微信机器人已启用")
		}
	}

	return server
}

// setupMiddleware configures the middleware stack
func (s *Server) setupMiddleware() {
	// CORS middleware (must run first so OPTIONS preflight works regardless of auth)
	s.router.Use(s.corsMiddleware)

	// Security response headers
	s.router.Use(s.securityHeadersMiddleware)

	// Authentication & request-id injection (runs before logging so logs include actor)
	var authCfg *AuthConfig
	if s.agentConfig != nil {
		authCfg = s.agentConfig.AuthConfig
	}
	if authMW, err := NewAuthMiddleware(authCfg); err != nil {
		klog.Fatalf("[Auth] 中间件初始化失败: %v", err)
	} else {
		s.router.Use(authMW.Middleware)
	}

	// Rate limit (must run after auth so it can key by actor identity)
	s.router.Use(s.rateLimitMiddleware)

	// Metrics (count/latency/in-flight) — placed after auth/rate-limit so 401/429
	// are counted with the actual status the client saw.
	s.router.Use(s.metricsMiddleware)

	// Logging middleware
	s.router.Use(s.loggingMiddleware)

	// Error handling middleware
	s.router.Use(s.errorHandlingMiddleware)

	// Request size limit middleware
	s.router.Use(s.requestSizeLimitMiddleware)
}

// setupRoutes configures the API routes
func (s *Server) setupRoutes() {
	// Prometheus scrape endpoint —— 暴露在根路径（非 /api/），符合 scraper 习惯。
	// 注意：metrics 端点不带 PII，但能泄露请求模式 / 系统负载，
	// 生产部署务必通过 reverse proxy 限制源 IP（见 docs/OBSERVABILITY.md）。
	s.router.Handle("/metrics", metrics.Default().Handler()).Methods("GET")

	// API v1 routes
	api := s.router.PathPrefix("/api").Subrouter()

	// Health check endpoint
	api.HandleFunc("/health", s.healthHandler).Methods("GET")
	api.HandleFunc("/health", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/health", s.methodNotAllowedHandler).Methods("POST", "PUT", "DELETE", "PATCH")

	// Version endpoint
	api.HandleFunc("/version", s.versionHandler).Methods("GET")
	api.HandleFunc("/version", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/version", s.methodNotAllowedHandler).Methods("POST", "PUT", "DELETE", "PATCH")

	// Query endpoints
	api.HandleFunc("/query", s.queryHandler).Methods("POST")
	api.HandleFunc("/query", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/query", s.methodNotAllowedHandler).Methods("GET", "PUT", "DELETE", "PATCH")

	// Stream endpoint
	api.HandleFunc("/stream", s.streamHandler).Methods("POST")
	api.HandleFunc("/stream", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/stream", s.methodNotAllowedHandler).Methods("GET", "PUT", "DELETE", "PATCH")

	// 🔥 命令批准/拒绝端点 - 使用RESTful路径参数
	api.HandleFunc("/approval/{approvalId}/approve", s.commandApproveHandler).Methods("POST")
	api.HandleFunc("/approval/{approvalId}/approve", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/approval/{approvalId}/reject", s.commandRejectHandler).Methods("POST")
	api.HandleFunc("/approval/{approvalId}/reject", s.optionsHandler).Methods("OPTIONS")

	// 🔥 安全配置端点
	api.HandleFunc("/config/security", s.HandleGetSecurityConfig).Methods("GET")
	api.HandleFunc("/config/security", s.HandleUpdateSecurityConfig).Methods("POST")
	api.HandleFunc("/config/security", s.optionsHandler).Methods("OPTIONS")

	// 🔧 自定义工具端点
	api.HandleFunc("/config/custom-tools", s.HandleGetCustomTools).Methods("GET")
	api.HandleFunc("/config/custom-tools", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/tools/register", s.HandleRegisterCustomTool).Methods("POST")
	api.HandleFunc("/tools/register", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/tools/test", s.HandleTestCustomTool).Methods("POST")
	api.HandleFunc("/tools/test", s.optionsHandler).Methods("OPTIONS")

	// 🔧 MCP服务器端点
	api.HandleFunc("/mcp/servers", s.HandleListMCPServers).Methods("GET")
	api.HandleFunc("/mcp/servers", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/mcp/servers/test", s.HandleTestMCPConnection).Methods("POST")
	api.HandleFunc("/mcp/servers/test", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/mcp/tools", s.HandleListMCPTools).Methods("GET")
	api.HandleFunc("/mcp/tools", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/mcp/tools/call", s.HandleCallMCPTool).Methods("POST")
	api.HandleFunc("/mcp/tools/call", s.optionsHandler).Methods("OPTIONS")

	// 🔧 技能（Skill）端点
	api.HandleFunc("/skills", s.listSkillsHandler).Methods("GET")
	api.HandleFunc("/skills", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/skills/validate", s.validateSkillHandler).Methods("POST")
	api.HandleFunc("/skills/validate", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/skills/test", s.testSkillHandler).Methods("POST")
	api.HandleFunc("/skills/test", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/skills/{name}", s.getSkillHandler).Methods("GET")
	api.HandleFunc("/skills/{name}", s.optionsHandler).Methods("OPTIONS")

	// SSH 批量执行端点
	api.HandleFunc("/batch/execute", s.batchExecuteHandler).Methods("POST")
	api.HandleFunc("/batch/execute", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/ssh/test", s.sshTestHandler).Methods("POST")
	api.HandleFunc("/ssh/test", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/ssh/pool/stats", s.sshPoolStatsHandler).Methods("GET")
	api.HandleFunc("/ssh/pool/stats", s.optionsHandler).Methods("OPTIONS")

	// 🤖 飞书机器人端点（动态注册，依赖 larkClient 是否初始化）
	// Webhook 在 NewServer 初始化后通过 registerLarkRoutes 注册
	api.HandleFunc("/lark/config", s.HandleGetLarkConfig).Methods("GET")
	api.HandleFunc("/lark/config", s.HandleUpdateLarkConfig).Methods("POST")
	api.HandleFunc("/lark/config", s.optionsHandler).Methods("OPTIONS")

	// 📱 微信机器人端点
	api.HandleFunc("/weixin/config", s.HandleGetWeixinConfig).Methods("GET")
	api.HandleFunc("/weixin/config", s.HandleUpdateWeixinConfig).Methods("POST")
	api.HandleFunc("/weixin/config", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/weixin/qrcode", s.HandleWeixinQRCode).Methods("POST")
	api.HandleFunc("/weixin/qrcode", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/weixin/qrcode/status", s.HandleWeixinQRCodeStatus).Methods("GET")
	api.HandleFunc("/weixin/qrcode/status", s.optionsHandler).Methods("OPTIONS")

	// 📊 定时调度器端点
	api.HandleFunc("/scheduler/config", s.HandleGetSchedulerConfig).Methods("GET")
	api.HandleFunc("/scheduler/config", s.HandleUpdateSchedulerConfig).Methods("POST")
	api.HandleFunc("/scheduler/config", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/scheduler/status", s.HandleGetSchedulerStatus).Methods("GET")
	api.HandleFunc("/scheduler/status", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/scheduler/trigger/daily-report", s.HandleTriggerDailyReport).Methods("POST")
	api.HandleFunc("/scheduler/trigger/daily-report", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/scheduler/trigger/alert-check", s.HandleTriggerAlertCheck).Methods("POST")
	api.HandleFunc("/scheduler/trigger/alert-check", s.optionsHandler).Methods("OPTIONS")

	// ⏰ 通用定时任务端点
	api.HandleFunc("/cron/tasks", s.HandleListCronTasks).Methods("GET")
	api.HandleFunc("/cron/tasks", s.HandleCreateCronTask).Methods("POST")
	api.HandleFunc("/cron/tasks", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/cron/tasks/{id}", s.HandleUpdateCronTask).Methods("PUT")
	api.HandleFunc("/cron/tasks/{id}", s.HandleDeleteCronTask).Methods("DELETE")
	api.HandleFunc("/cron/tasks/{id}", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/cron/tasks/{id}/trigger", s.HandleTriggerCronTask).Methods("POST")
	api.HandleFunc("/cron/tasks/{id}/trigger", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/cron/tasks/{id}/history", s.HandleGetCronTaskHistory).Methods("GET")
	api.HandleFunc("/cron/tasks/{id}/history", s.optionsHandler).Methods("OPTIONS")

	// 🧠 Self-Improving 管理面 API（Phase 1 前后端联调）
	// 18 路由：lessons CRUD + proposed + reflect + patches + outcomes + re-embed + skills + memory
	// 详见 pkg/http/improve_handlers.go 头部注释
	s.setupImproveRoutes(api)

	// 🌐 网络设备资产、配置、变更、巡检与告警 API。
	s.setupNetworkRoutes(api)
}

// Start starts the HTTP server
func (s *Server) Start(ctx context.Context) error {
	tlsEnabled := s.config.TLSCertFile != "" && s.config.TLSKeyFile != ""
	if tlsEnabled {
		klog.Infof("Starting HTTPS server on %s (cert=%s)", s.httpServer.Addr, s.config.TLSCertFile)
	} else {
		klog.Infof("Starting HTTP server on %s", s.httpServer.Addr)
	}

	// Start server in a goroutine
	serverErr := make(chan error, 1)
	serverStarted := make(chan bool, 1)

	go func() {
		var err error
		if tlsEnabled {
			err = s.httpServer.ListenAndServeTLS(s.config.TLSCertFile, s.config.TLSKeyFile)
		} else {
			err = s.httpServer.ListenAndServe()
		}
		if err != nil && err != http.ErrServerClosed {
			serverErr <- fmt.Errorf("HTTP server failed to start: %w", err)
		}
	}()

	// Check if server started successfully
	go func() {
		time.Sleep(100 * time.Millisecond)
		// Try to connect to verify server is running
		if conn, err := net.Dial("tcp", s.httpServer.Addr); err == nil {
			conn.Close()
			serverStarted <- true
		}
	}()

	// Wait for server startup confirmation first
	select {
	case <-serverStarted:
		klog.Info("🎉 HTTP server started successfully!")
		klog.Infof("🌐 Server is ready to accept requests at http://%s", s.httpServer.Addr)
	case err := <-serverErr:
		return err
	case <-time.After(2 * time.Second):
		klog.Warning("Server startup verification timed out, but continuing...")
	}

	// Now wait for context cancellation or server error
	select {
	case err := <-serverErr:
		return err
	case <-ctx.Done():
		klog.Info("Shutting down HTTP server...")
		return s.Shutdown()
	}
}

// Shutdown gracefully shuts down the HTTP server
func (s *Server) Shutdown() error {
	// 停止定时调度器
	if s.scheduler != nil {
		s.scheduler.Stop()
		klog.V(2).Info("[Server] 定时调度器已停止")
	}

	// 关闭飞书客户端
	if s.larkClient != nil {
		s.larkClient.Close()
		klog.V(2).Info("[Server] 飞书机器人客户端已关闭")
	}

	// 关闭微信客户端
	if s.weixinClient != nil {
		s.weixinClient.Stop()
		klog.V(2).Info("[Server] 微信机器人客户端已关闭")
	}

	// 关闭 SSH 连接池
	if s.sshPool != nil {
		s.sshPool.Close()
		klog.V(2).Info("[Server] SSH 连接池已关闭")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := s.httpServer.Shutdown(ctx); err != nil {
		return fmt.Errorf("HTTP server shutdown failed: %w", err)
	}

	klog.Info("HTTP server shut down successfully")
	return nil
}

// StartWithGracefulShutdown starts the server and handles graceful shutdown
func (s *Server) StartWithGracefulShutdown() error {
	// Create context that listens for interrupt signals
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	klog.Infof("Starting kubelet-wuhrai HTTP server on %s", s.httpServer.Addr)
	klog.Info("Press Ctrl+C to stop the server")

	// Start the server
	return s.Start(ctx)
}

// GetRouter returns the router instance for testing or external route registration
func (s *Server) GetRouter() *mux.Router {
	return s.router
}

// initLarkClient 初始化飞书机器人客户端
func (s *Server) initLarkClient() (*lark.Client, error) {
	if s.agentConfig == nil || s.agentConfig.LarkConfig == nil {
		return nil, fmt.Errorf("飞书配置为空")
	}

	queryFunc := s.buildQueryFunc()
	return lark.NewClient(s.agentConfig.LarkConfig, queryFunc)
}

// initScheduler 初始化定时调度器
func (s *Server) initScheduler() {
	if s.larkClient == nil || s.sshPool == nil {
		klog.V(2).Info("[Scheduler] 飞书客户端或 SSH 连接池未就绪，跳过调度器初始化")
		return
	}

	queryFunc := s.buildQueryFunc()
	s.scheduler = scheduler.NewScheduler(s.larkClient, s.sshPool, queryFunc)

	// 加载自定义定时任务
	if s.agentConfig != nil && s.agentConfig.CronFile != "" {
		if err := s.scheduler.LoadCronTasks(s.agentConfig.CronFile); err != nil {
			klog.Warningf("[Scheduler] 加载 crontab 任务失败: %v", err)
		}
	}

	klog.Info("📊 [Scheduler] 定时调度器已初始化（等待配置启动）")
}

// buildQueryFunc 构建查询函数闭包（供飞书客户端和调度器共用）
func (s *Server) buildQueryFunc() lark.QueryFunc {
	return func(ctx context.Context, query string, hostConfig *lark.SSHHostConfig) (*lark.QueryResult, error) {
		// 将 lark.SSHHostConfig 转换为 http.SSHHostConfig 用于 QueryRequest
		var sshHostCfg *SSHHostConfig
		if hostConfig != nil {
			sshHostCfg = &SSHHostConfig{
				ID:       hostConfig.ID,
				Name:     hostConfig.Name,
				IP:       hostConfig.IP,
				Port:     hostConfig.Port,
				Username: hostConfig.Username,
				Password: hostConfig.Password,
				KeyPath:  hostConfig.KeyPath,
				AuthType: hostConfig.AuthType,
			}
		}

		// 构建 QueryRequest
		larkCfg := s.agentConfig.LarkConfig
		req := &QueryRequest{
			Query: query,
			Config: &QueryConfig{
				Provider:        larkCfg.Provider,
				Model:           larkCfg.Model,
				ApiKey:          larkCfg.ApiKey,
				BaseUrl:         larkCfg.BaseUrl,
				SkipPermissions: true, // 飞书消息无法交互式审批
				HostConfig:      sshHostCfg,
			},
		}

		// 创建对话并执行
		doc := ui.NewDocument()
		conversation := s.createConversation(req, doc)
		if err := conversation.Init(ctx, doc); err != nil {
			return &lark.QueryResult{Success: false, Error: "初始化对话失败: " + err.Error()}, nil
		}
		defer conversation.Close()

		err := conversation.RunOneRound(ctx, query)
		blocks := s.collectBlocks(doc)
		textResult := s.extractTextFromBlocks(blocks)

		// 提取工具调用信息
		var toolName, command string
		for _, block := range blocks {
			if block.Type == "function_call" {
				toolName = block.Description
				if result, ok := block.Result.(map[string]interface{}); ok {
					if cmd, exists := result["command"]; exists {
						command = fmt.Sprintf("%v", cmd)
					}
				}
			}
		}

		serverName := ""
		if hostConfig != nil {
			serverName = hostConfig.IP
		}

		if err != nil {
			return &lark.QueryResult{
				Success:  false,
				Error:    err.Error(),
				Data:     textResult,
				Server:   serverName,
				ToolName: toolName,
				Command:  command,
			}, nil
		}

		return &lark.QueryResult{
			Success:  true,
			Data:     textResult,
			Server:   serverName,
			ToolName: toolName,
			Command:  command,
		}, nil
	}
}

// initWeixinClient 初始化微信机器人客户端
func (s *Server) initWeixinClient() (*weixin.Client, error) {
	if s.agentConfig == nil || s.agentConfig.WeixinConfig == nil {
		return nil, fmt.Errorf("微信配置为空")
	}

	queryFunc := s.buildWeixinQueryFunc()
	return weixin.NewClient(s.agentConfig.WeixinConfig, queryFunc)
}

// buildWeixinQueryFunc 构建微信查询函数闭包（使用 WEIXIN_LLM_* 配置）
func (s *Server) buildWeixinQueryFunc() weixin.QueryFunc {
	return func(ctx context.Context, query string, hostConfig *weixin.SSHHostConfig, chatApprovalFunc weixin.ChatApprovalFunc) (*weixin.QueryResult, error) {
		// 将 weixin.SSHHostConfig 转换为 http.SSHHostConfig
		var sshHostCfg *SSHHostConfig
		if hostConfig != nil {
			sshHostCfg = &SSHHostConfig{
				ID:       hostConfig.ID,
				Name:     hostConfig.Name,
				IP:       hostConfig.IP,
				Port:     hostConfig.Port,
				Username: hostConfig.Username,
				Password: hostConfig.Password,
				KeyPath:  hostConfig.KeyPath,
				AuthType: hostConfig.AuthType,
			}
		}

		// 使用微信独立的 LLM 配置
		wxCfg := s.agentConfig.WeixinConfig
		req := &QueryRequest{
			Query: query,
			Config: &QueryConfig{
				Provider:        wxCfg.Provider,
				Model:           wxCfg.Model,
				ApiKey:          wxCfg.ApiKey,
				BaseUrl:         wxCfg.BaseUrl,
				SkipPermissions: true, // 微信消息无法交互式审批
				HostConfig:      sshHostCfg,
			},
		}

		// 创建对话并执行
		doc := ui.NewDocument()
		conversation := s.createConversation(req, doc)
		// 设置聊天审批回调（微信/飞书交互式审批）
		if chatApprovalFunc != nil {
			conversation.ChatApprovalFunc = chatApprovalFunc
		}
		if err := conversation.Init(ctx, doc); err != nil {
			return &weixin.QueryResult{Success: false, Error: "初始化对话失败: " + err.Error()}, nil
		}
		defer conversation.Close()

		err := conversation.RunOneRound(ctx, query)
		blocks := s.collectBlocks(doc)
		textResult := s.extractTextFromBlocks(blocks)

		// 提取工具调用信息
		var toolName, command string
		for _, block := range blocks {
			if block.Type == "function_call" {
				toolName = block.Description
				if result, ok := block.Result.(map[string]interface{}); ok {
					if cmd, exists := result["command"]; exists {
						command = fmt.Sprintf("%v", cmd)
					}
				}
			}
		}

		serverName := ""
		if hostConfig != nil {
			serverName = hostConfig.IP
		}

		if err != nil {
			return &weixin.QueryResult{
				Success:  false,
				Error:    err.Error(),
				Data:     textResult,
				Server:   serverName,
				ToolName: toolName,
				Command:  command,
			}, nil
		}

		return &weixin.QueryResult{
			Success:  true,
			Data:     textResult,
			Server:   serverName,
			ToolName: toolName,
			Command:  command,
		}, nil
	}
}

// DefaultServerConfig returns a default server configuration
func DefaultServerConfig() *ServerConfig {
	return &ServerConfig{
		Host:    "0.0.0.0",
		Port:    2081,
		Timeout: 30 * time.Second,
		CORS: CORSConfig{
			AllowedOrigins: []string{"*"},
			AllowedMethods: []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"},
			AllowedHeaders: []string{"Content-Type", "Authorization", "X-Requested-With"},
		},
	}
}
