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
//
// This software is based on kubectl-ai by Google Cloud Platform:
// https://github.com/GoogleCloudPlatform/kubectl-ai

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/st-lzh/kubelet-wuhrai/gollm"
	"github.com/st-lzh/kubelet-wuhrai/pkg/agent"
	httpserver "github.com/st-lzh/kubelet-wuhrai/pkg/http"
	"github.com/st-lzh/kubelet-wuhrai/pkg/journal"
	"github.com/st-lzh/kubelet-wuhrai/pkg/lark"
	"github.com/st-lzh/kubelet-wuhrai/pkg/mcp"
	"github.com/st-lzh/kubelet-wuhrai/pkg/tools"
	"github.com/st-lzh/kubelet-wuhrai/pkg/ui"
	"github.com/st-lzh/kubelet-wuhrai/pkg/weixin"

	"k8s.io/klog/v2"
	"sigs.k8s.io/yaml"
)

// Using the defaults from goreleaser as per https://goreleaser.com/cookbooks/using-main.version/
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func BuildRootCommand(opt *Options) (*cobra.Command, error) {
	rootCmd := &cobra.Command{
		Use:   "kubelet-wuhrai",
		Short: "A CLI tool to interact with Kubernetes using natural language",
		Long:  "kubelet-wuhrai is a command-line tool that allows you to interact with your Kubernetes cluster using natural language queries. It leverages large language models to understand your intent and translate it into kubectl",
		Args:  cobra.MaximumNArgs(1), // Only one positional arg is allowed.
		RunE: func(cmd *cobra.Command, args []string) error {
			return RunRootCommand(cmd.Context(), *opt, args)
		},
	}

	rootCmd.AddCommand(&cobra.Command{
		Use:   "version",
		Short: "Print the version number of kubelet-wuhrai",
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Printf("version: %s\ncommit: %s\ndate: %s\n", version, commit, date)
			os.Exit(0)
		},
	})

	rootCmd.AddCommand(newBackupCommand())
	rootCmd.AddCommand(newRestoreCommand())
	rootCmd.AddCommand(newSecretsCommand())
	rootCmd.AddCommand(newLessonsCommand())

	if err := opt.bindCLIFlags(rootCmd.Flags()); err != nil {
		return nil, err
	}
	return rootCmd, nil
}

type Options struct {
	ProviderID string `json:"llmProvider,omitempty"`
	ModelID    string `json:"model,omitempty"`
	// SkipPermissions is a flag to skip asking for confirmation before executing kubectl commands
	// that modifies resources in the cluster.
	SkipPermissions bool `json:"skipPermissions,omitempty"`
	// EnableToolUseShim is a flag to enable tool use shim.
	// TODO(droot): figure out a better way to discover if the model supports tool use
	// and set this automatically.
	EnableToolUseShim bool `json:"enableToolUseShim,omitempty"`
	// Quiet flag indicates if the agent should run in non-interactive mode.
	// It requires a query to be provided as a positional argument.
	Quiet     bool `json:"quiet,omitempty"`
	MCPServer bool `json:"mcpServer,omitempty"`
	MCPClient bool `json:"mcpClient,omitempty"`
	// ExternalTools enables discovery and exposure of external MCP tools (only works with --mcp-server)
	ExternalTools bool `json:"externalTools,omitempty"`
	MaxIterations int  `json:"maxIterations,omitempty"`

	// KubeConfigPath is the path to the kubeconfig file.
	// If not provided, the default kubeconfig path will be used.
	KubeConfigPath string `json:"kubeConfigPath,omitempty"`

	PromptTemplateFilePath string   `json:"promptTemplateFilePath,omitempty"`
	ExtraPromptPaths       []string `json:"extraPromptPaths,omitempty"`
	TracePath              string   `json:"tracePath,omitempty"`
	RemoveWorkDir          bool     `json:"removeWorkDir,omitempty"`
	ToolConfigPaths        []string `json:"toolConfigPaths,omitempty"`

	// SkipVerifySSL is a flag to skip verifying the SSL certificate of the LLM provider.
	SkipVerifySSL bool `json:"skipVerifySSL,omitempty"`

	// StreamingOutput enables streaming output for AI responses.
	StreamingOutput bool `json:"streamingOutput,omitempty"`

	// Query is the direct query to process (non-interactive mode)
	Query string `json:"query,omitempty"`

	// Interactive enables interactive mode for continuous conversation
	Interactive bool `json:"interactive,omitempty"`

	// OutputFormat specifies the output format (text, json, yaml)
	OutputFormat string `json:"outputFormat,omitempty"`

	// HTTPServer enables HTTP API server mode
	HTTPServer bool `json:"httpServer,omitempty"`

	// HTTPPort specifies the HTTP server port
	HTTPPort int `json:"httpPort,omitempty"`

	// HTTPHost specifies the HTTP server host
	HTTPHost string `json:"httpHost,omitempty"`

	// HostsFile 主机清单文件路径（YAML）
	HostsFile string `json:"hostsFile,omitempty"`

	// SkillsDir 技能定义目录路径
	SkillsDir string `json:"skillsDir,omitempty"`

	// SkillsSource 技能来源 URI；优先级高于 SkillsDir。
	// 支持 file:///abs/path 或 git+https://host/repo.git[?ref=main&path=skills/]
	// （也支持 git+ssh://、git+http://）。git 模式启动时自动 clone/pull 到本地缓存。
	SkillsSource string `json:"skillsSource,omitempty"`

	// SkillsCacheDir 是 git 模式下 skill 仓库的本地缓存根目录；
	// 留空时使用 $HOME/.cache/kubelet-wuhrai/skills。
	SkillsCacheDir string `json:"skillsCacheDir,omitempty"`

	// MemoryDir 记忆系统目录路径
	MemoryDir string `json:"memoryDir,omitempty"`

	// NetworkDir 网络设备资产、配置快照、审批和审计的持久化目录。
	NetworkDir string `json:"networkDir,omitempty"`

	// CronFile 定时任务配置文件路径（YAML）
	CronFile string `json:"cronFile,omitempty"`

	// HTTPAuthEnabled 启用 HTTP API 鉴权（API Key + 可选 OIDC）。生产模式必须打开。
	HTTPAuthEnabled bool `json:"httpAuthEnabled,omitempty"`

	// HTTPAPIKeysFile 是 API Key YAML 文件路径，格式见 docs/PRODUCTION.md。
	HTTPAPIKeysFile string `json:"httpApiKeysFile,omitempty"`

	// HTTPOIDCIssuerURL 是 OIDC Provider 的 issuer URL（例如 https://login.example.com）。
	HTTPOIDCIssuerURL string `json:"httpOidcIssuerUrl,omitempty"`

	// HTTPOIDCClientID 是期望的 audience（aud claim 必须包含这个值）。
	HTTPOIDCClientID string `json:"httpOidcClientId,omitempty"`

	// HTTPRateLimitRPS 是每个 actor 每秒允许的请求数；0 = 关闭限流。
	HTTPRateLimitRPS float64 `json:"httpRateLimitRps,omitempty"`

	// HTTPRateLimitBurst 是允许的瞬时突发数；建议为 RPS 的 2-4 倍。
	HTTPRateLimitBurst int `json:"httpRateLimitBurst,omitempty"`

	// HTTPTLSCertFile 是 TLS 证书路径；与 HTTPTLSKeyFile 同时设置才启用 HTTPS。
	HTTPTLSCertFile string `json:"httpTlsCertFile,omitempty"`

	// HTTPTLSKeyFile 是 TLS 私钥路径。
	HTTPTLSKeyFile string `json:"httpTlsKeyFile,omitempty"`

	// HTTPSkillDiscovery 启用后，每个 skill 不再作为独立 LLM tool 注册；
	// 仅暴露 list_skills + invoke_skill 两个元工具，规避大量 skill 撑爆 system prompt。
	HTTPSkillDiscovery bool `json:"httpSkillDiscovery,omitempty"`

	// ---- Self-Improving Agent（Lesson Loop）----
	// 开启后：每次 skill 执行后落 outcome → 失败自动转 lesson →
	// 下次启动会话时把相关 lesson 注入 system prompt → 用户可调 `lessons reflect/approve` 审核。
	// 详见 docs/SELF_IMPROVING_AGENT.md。

	// ImproveEnabled 总开关。默认关闭（保持原有行为）。
	ImproveEnabled bool `json:"improveEnabled,omitempty"`

	// ImproveDir 是 self-improving 三件套的基目录；不设则用 ~/.kubelet-wuhrai/improve/。
	// 下面三个路径会派生：
	//   <dir>/outcomes/      —— skill 执行结果按天 jsonl（Capturer）
	//   <dir>/lessons.json   —— 已批准的 lesson（LessonStore）
	//   <dir>/proposed.json  —— 待审批的 lesson 提案
	ImproveDir string `json:"improveDir,omitempty"`

	// ImproveEmbeddingBaseURL / APIKey / Model 配置 lesson 检索用的 embedding 后端。
	// 任一为空时退化为 NullEmbeddingClient（按关键字 + 时间倒序检索，仍可用）。
	// 支持任何 OpenAI 兼容端点：OpenAI / 阿里通义 / 百川 / vLLM / ollama。
	ImproveEmbeddingBaseURL string `json:"improveEmbeddingBaseUrl,omitempty"`
	ImproveEmbeddingAPIKey  string `json:"improveEmbeddingApiKey,omitempty"`
	ImproveEmbeddingModel   string `json:"improveEmbeddingModel,omitempty"`

	// ImproveRecallTopK 会话启动时注入到系统提示词的 lesson 上限。默认 5。
	ImproveRecallTopK int `json:"improveRecallTopK,omitempty"`

	// ImproveAutoReflectInterval 自动定时反思的间隔（如 "24h" / "30m"）。
	// 空字符串或 "0" → 关闭自动反思（默认）；运维需要手动跑 `lessons reflect` 或前端按钮触发。
	// 推荐生产开启 "24h" + cron-like 节奏：每天自动从最近失败里聚合提案，运维只管审批。
	ImproveAutoReflectInterval string `json:"improveAutoReflectInterval,omitempty"`

	// ImproveAutoReflectMinFailures 自动反思的最小失败阈值（同 args 签名失败 >= 这个数才起草）。
	// 默认 2。
	ImproveAutoReflectMinFailures int `json:"improveAutoReflectMinFailures,omitempty"`

	// ImproveAutoReflectWindowDays 自动反思的回看时间窗（天）。默认 7。
	ImproveAutoReflectWindowDays int `json:"improveAutoReflectWindowDays,omitempty"`

	// ImproveFrontendURL 是 Wuhr-AI-ops 前端的 base URL（如 https://ops.example.com）。
	// 用于在飞书 / 微信通知卡片里生成"去审批"按钮的深链接（拼 /improve/lessons）。
	// 不设 → 卡片仍可发，但不带跳转按钮。
	ImproveFrontendURL string `json:"improveFrontendUrl,omitempty"`
}

var defaultToolConfigPaths = []string{
	filepath.Join("{CONFIG}", "kubelet-wuhrai", "tools.yaml"),
	filepath.Join("{HOME}", ".config", "kubelet-wuhrai", "tools.yaml"),
}

var defaultConfigPaths = []string{
	filepath.Join("{CONFIG}", "kubelet-wuhrai", "config.yaml"),
	filepath.Join("{HOME}", ".config", "kubelet-wuhrai", "config.yaml"),
}

func (o *Options) InitDefaults() {
	o.ProviderID = "deepseek"
	o.ModelID = "deepseek-chat"
	// by default, confirm before executing kubectl commands that modify resources in the cluster.
	o.SkipPermissions = false
	o.MCPServer = false
	o.MCPClient = false
	// by default, external tools are disabled (only works with --mcp-server)
	o.ExternalTools = false
	// DeepSeek models support tool use natively, so we don't need shim.
	o.EnableToolUseShim = false
	o.Quiet = false
	o.MCPServer = false
	o.MaxIterations = 20
	o.KubeConfigPath = ""
	o.PromptTemplateFilePath = ""
	o.ExtraPromptPaths = []string{}
	o.TracePath = filepath.Join(os.TempDir(), "kubelet-wuhrai-trace.txt")
	o.RemoveWorkDir = false
	o.ToolConfigPaths = defaultToolConfigPaths

	// Default to not skipping SSL verification
	o.SkipVerifySSL = false

	// Default to enabling streaming output for better user experience
	o.StreamingOutput = true

	// 默认参数设置
	o.Query = ""
	o.Interactive = false
	o.OutputFormat = "text"

	// HTTP服务器默认配置
	o.HTTPServer = false
	o.HTTPPort = 2081
	o.HTTPHost = "0.0.0.0"
}

func (o *Options) LoadConfiguration(b []byte) error {
	if err := yaml.Unmarshal(b, &o); err != nil {
		return fmt.Errorf("parsing configuration: %w", err)
	}
	return nil
}

func (o *Options) LoadConfigurationFile() error {
	configPaths := defaultConfigPaths
	for _, configPath := range configPaths {
		pathWithPlaceholdersExpanded := configPath

		if strings.Contains(pathWithPlaceholdersExpanded, "{CONFIG}") {
			configDir, err := os.UserConfigDir()
			if err != nil {
				return fmt.Errorf("getting user config directory (for config file path %q): %w", configPath, err)
			}
			pathWithPlaceholdersExpanded = strings.ReplaceAll(pathWithPlaceholdersExpanded, "{CONFIG}", configDir)
		}

		if strings.Contains(pathWithPlaceholdersExpanded, "{HOME}") {
			homeDir, err := os.UserHomeDir()
			if err != nil {
				return fmt.Errorf("getting user home directory (for config file path %q): %w", configPath, err)
			}
			pathWithPlaceholdersExpanded = strings.ReplaceAll(pathWithPlaceholdersExpanded, "{HOME}", homeDir)
		}

		configPath = filepath.Clean(pathWithPlaceholdersExpanded)
		configBytes, err := os.ReadFile(configPath)
		if err != nil {
			if os.IsNotExist(err) {
				// ignore missing config files, they are optional
			} else {
				fmt.Fprintf(os.Stderr, "warning: could not load defaults from %q: %v\n", configPath, err)
			}
		}
		if len(configBytes) > 0 {
			if err := o.LoadConfiguration(configBytes); err != nil {
				fmt.Fprintf(os.Stderr, "warning: error loading configuration from %q: %v\n", configPath, err)
			}
		}
	}
	return nil
}

func main() {
	ctx := context.Background()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		sig := <-sigCh
		klog.Flush()
		fmt.Fprintf(os.Stderr, "Received signal, shutting down... %s\n", sig)
		os.Exit(0)
	}()

	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	// klog setup must happen before Cobra parses any flags

	// add commandline flags for logging
	klogFlags := flag.NewFlagSet("klog", flag.ExitOnError)
	klog.InitFlags(klogFlags)

	klogFlags.Set("logtostderr", "false")
	klogFlags.Set("log_file", filepath.Join(os.TempDir(), "kubelet-wuhrai.log"))

	defer klog.Flush()

	var opt Options

	opt.InitDefaults()

	// load YAML config values
	if err := opt.LoadConfigurationFile(); err != nil {
		return fmt.Errorf("failed to load config file: %w", err)
	}

	rootCmd, err := BuildRootCommand(&opt)
	if err != nil {
		return err
	}

	// cobra has to know that we pass pass flags with flag lib, otherwise it creates conflict with flags.parse() method
	// We add just the klog flags we want, not all the klog flags (there are a lot, most of them are very niche)
	rootCmd.PersistentFlags().AddGoFlag(klogFlags.Lookup("v"))
	rootCmd.PersistentFlags().AddGoFlag(klogFlags.Lookup("alsologtostderr"))

	// do this early, before the third-party code logs anything.
	redirectStdLogToKlog()

	if err := rootCmd.ExecuteContext(ctx); err != nil {
		return err
	}

	return nil
}

func (opt *Options) bindCLIFlags(f *pflag.FlagSet) error {
	f.IntVar(&opt.MaxIterations, "max-iterations", opt.MaxIterations, "代理在放弃之前尝试的最大迭代次数")
	f.StringVar(&opt.KubeConfigPath, "kubeconfig", opt.KubeConfigPath, "kubeconfig文件的路径")
	f.StringVar(&opt.PromptTemplateFilePath, "prompt-template-file-path", opt.PromptTemplateFilePath, "自定义提示模板文件的路径")
	f.StringArrayVar(&opt.ExtraPromptPaths, "extra-prompt-paths", opt.ExtraPromptPaths, "额外的提示模板路径")
	f.StringVar(&opt.TracePath, "trace-path", opt.TracePath, "跟踪文件的路径")
	f.BoolVar(&opt.RemoveWorkDir, "remove-workdir", opt.RemoveWorkDir, "执行后删除临时工作目录")

	f.StringVar(&opt.ProviderID, "llm-provider", opt.ProviderID, "语言模型提供商")
	f.StringVar(&opt.ModelID, "model", opt.ModelID, "语言模型，例如 deepseek-chat, deepseek-coder, qwen-plus, doubao-pro-4k")
	f.BoolVar(&opt.SkipPermissions, "skip-permissions", opt.SkipPermissions, "(危险) 跳过在执行修改资源的kubectl命令前的确认询问")
	f.BoolVar(&opt.MCPServer, "mcp-server", opt.MCPServer, "以MCP服务器模式运行")
	f.BoolVar(&opt.ExternalTools, "external-tools", opt.ExternalTools, "在MCP服务器模式下，发现并暴露外部MCP工具")
	f.StringArrayVar(&opt.ToolConfigPaths, "custom-tools-config", opt.ToolConfigPaths, "自定义工具配置文件或目录的路径")
	f.BoolVar(&opt.MCPClient, "mcp-client", opt.MCPClient, "启用MCP客户端模式以连接到外部MCP服务器")
	f.BoolVar(&opt.EnableToolUseShim, "enable-tool-use-shim", opt.EnableToolUseShim, "启用工具使用垫片")
	f.BoolVar(&opt.Quiet, "quiet", opt.Quiet, "以非交互模式运行，需要提供查询作为位置参数")

	f.BoolVar(&opt.SkipVerifySSL, "skip-verify-ssl", opt.SkipVerifySSL, "跳过验证LLM提供商的SSL证书")
	f.BoolVar(&opt.StreamingOutput, "stream", opt.StreamingOutput, "启用流式输出，实时显示AI响应")
	f.StringVar(&opt.Query, "query", opt.Query, "直接执行的查询内容（非交互模式）")
	f.BoolVar(&opt.Interactive, "interactive", opt.Interactive, "启用交互模式进行连续对话")
	f.StringVar(&opt.OutputFormat, "output-format", opt.OutputFormat, "输出格式 (text, json, yaml)")

	// HTTP服务器相关参数
	f.BoolVar(&opt.HTTPServer, "http-server", opt.HTTPServer, "启用HTTP API服务器模式")
	f.IntVar(&opt.HTTPPort, "http-port", opt.HTTPPort, "HTTP服务器端口")
	f.StringVar(&opt.HTTPHost, "http-host", opt.HTTPHost, "HTTP服务器主机地址")

	// 文件化配置参数
	f.StringVar(&opt.HostsFile, "hosts-file", opt.HostsFile, "主机清单文件路径（YAML），类似 Ansible inventory")
	f.StringVar(&opt.SkillsDir, "skills-dir", opt.SkillsDir, "技能定义目录路径，加载目录中的 YAML 技能文件")
	f.StringVar(&opt.SkillsSource, "skills-source", opt.SkillsSource,
		"技能来源 URI，优先级高于 --skills-dir。支持 file:///path 或 git+https://host/repo.git[?ref=main&path=skills/]")
	f.StringVar(&opt.SkillsCacheDir, "skills-cache-dir", opt.SkillsCacheDir,
		"git 模式下 skill 仓库的本地缓存根目录，留空时使用 $HOME/.cache/kubelet-wuhrai/skills")
	f.StringVar(&opt.MemoryDir, "memory-dir", opt.MemoryDir, "记忆系统目录路径，存放 MEMORY.md 和每日日志")
	f.StringVar(&opt.NetworkDir, "network-dir", opt.NetworkDir, "网络设备资产、配置快照、变更审批与审计的持久化目录")
	f.StringVar(&opt.CronFile, "cron-file", opt.CronFile, "定时任务配置文件路径（YAML），定义通用 AI 定时任务")

	// HTTP 鉴权参数（生产环境必须开启）
	f.BoolVar(&opt.HTTPAuthEnabled, "http-auth", opt.HTTPAuthEnabled, "启用 HTTP API 鉴权（API Key + 可选 OIDC）")
	f.StringVar(&opt.HTTPAPIKeysFile, "http-api-keys-file", opt.HTTPAPIKeysFile, "API Key YAML 文件路径")
	f.StringVar(&opt.HTTPOIDCIssuerURL, "http-oidc-issuer-url", opt.HTTPOIDCIssuerURL, "OIDC Provider issuer URL（启用人类用户登录）")
	f.StringVar(&opt.HTTPOIDCClientID, "http-oidc-client-id", opt.HTTPOIDCClientID, "OIDC client ID / audience（aud claim 必须包含此值）")

	// HTTP 限流参数（按 actor 限流；0 = 关闭）
	f.Float64Var(&opt.HTTPRateLimitRPS, "http-rate-limit-rps", opt.HTTPRateLimitRPS, "每 actor 每秒允许的请求数；0 表示关闭限流")
	f.IntVar(&opt.HTTPRateLimitBurst, "http-rate-limit-burst", opt.HTTPRateLimitBurst, "瞬时突发上限；默认为 RPS 的 3 倍")

	// HTTP TLS 参数（同时设置才启用 HTTPS）
	f.StringVar(&opt.HTTPTLSCertFile, "http-tls-cert", opt.HTTPTLSCertFile, "TLS 证书文件路径（PEM）")
	f.StringVar(&opt.HTTPTLSKeyFile, "http-tls-key", opt.HTTPTLSKeyFile, "TLS 私钥文件路径（PEM）")

	// Skill discovery 元工具模式（应对大量 skill 注册撑爆 system prompt）
	f.BoolVar(&opt.HTTPSkillDiscovery, "http-skill-discovery", opt.HTTPSkillDiscovery,
		"启用 skill discovery 元工具模式：仅暴露 list_skills + invoke_skill 而非全量注册")

	// Self-Improving Agent
	f.BoolVar(&opt.ImproveEnabled, "improve-enabled", opt.ImproveEnabled,
		"启用 self-improving lesson loop：失败 outcome 自动转 lesson，下次相关任务前注入 prompt")
	f.StringVar(&opt.ImproveDir, "improve-dir", opt.ImproveDir,
		"self-improving 三件套基目录（outcomes/ + lessons.json + proposed.json）。默认 ~/.kubelet-wuhrai/improve/")
	f.StringVar(&opt.ImproveEmbeddingBaseURL, "improve-embedding-base-url", opt.ImproveEmbeddingBaseURL,
		"embedding API base URL（OpenAI 兼容）。空 = NullEmbeddingClient，按关键字检索")
	f.StringVar(&opt.ImproveEmbeddingAPIKey, "improve-embedding-api-key", opt.ImproveEmbeddingAPIKey,
		"embedding API key；通常通过环境变量注入而非命令行")
	f.StringVar(&opt.ImproveEmbeddingModel, "improve-embedding-model", opt.ImproveEmbeddingModel,
		"embedding 模型名（如 text-embedding-3-small / text-embedding-v3）")
	f.IntVar(&opt.ImproveRecallTopK, "improve-recall-top-k", opt.ImproveRecallTopK,
		"会话启动时注入到 system prompt 的 lesson 上限。默认 5")
	f.StringVar(&opt.ImproveAutoReflectInterval, "improve-auto-reflect-interval", opt.ImproveAutoReflectInterval,
		"自动定时反思的间隔（如 24h / 30m）；空 / 0 → 关闭自动反思")
	f.IntVar(&opt.ImproveAutoReflectMinFailures, "improve-auto-reflect-min-failures", opt.ImproveAutoReflectMinFailures,
		"自动反思的最小失败阈值；默认 2")
	f.IntVar(&opt.ImproveAutoReflectWindowDays, "improve-auto-reflect-window-days", opt.ImproveAutoReflectWindowDays,
		"自动反思的回看时间窗（天）；默认 7")
	f.StringVar(&opt.ImproveFrontendURL, "improve-frontend-url", opt.ImproveFrontendURL,
		"前端 base URL（用于飞书通知卡片的'去审批'按钮深链接）")

	return nil
}

// validateOptions 验证命令行参数的有效性和一致性
func validateOptions(opt *Options, args []string) error {
	// 验证输出格式
	validFormats := []string{"text", "json", "yaml"}
	if opt.OutputFormat != "" {
		found := false
		for _, format := range validFormats {
			if opt.OutputFormat == format {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("无效的输出格式 '%s'，支持的格式: %v", opt.OutputFormat, validFormats)
		}
	}

	// 确定查询来源：--query参数 > 位置参数 > 交互模式
	if opt.Query == "" && len(args) > 0 {
		opt.Query = strings.Join(args, " ")
	}

	// 如果没有查询且不是交互模式，则启用交互模式
	if opt.Query == "" && !opt.Interactive {
		opt.Interactive = true
	}

	// Quiet模式与Interactive模式互斥
	if opt.Quiet && opt.Interactive {
		return fmt.Errorf("--quiet 和 --interactive 不能同时使用")
	}

	// 如果使用Quiet模式，必须提供查询
	if opt.Quiet && opt.Query == "" {
		return fmt.Errorf("--quiet 模式需要提供查询内容")
	}

	return nil
}

func RunRootCommand(ctx context.Context, opt Options, args []string) error {
	var err error // Declare err once for the whole function

	// 参数验证和模式确定
	if err = validateOptions(&opt, args); err != nil {
		return fmt.Errorf("参数验证失败: %w", err)
	}

	// 验证标志组合
	if opt.ExternalTools && !opt.MCPServer {
		return fmt.Errorf("--external-tools只能与--mcp-server一起使用")
	}

	// 按优先级解析kubeconfig路径：标志/环境变量 > KUBECONFIG > 默认路径
	if err = resolveKubeConfigPath(&opt); err != nil {
		return fmt.Errorf("解析kubeconfig路径失败: %w", err)
	}

	if opt.MCPServer {
		if err = startMCPServer(ctx, opt); err != nil {
			return fmt.Errorf("启动MCP服务器失败: %w", err)
		}
		return nil // MCP server mode blocks, so we return here
	}

	// HTTP服务器模式
	if opt.HTTPServer {
		if err = startHTTPServer(ctx, opt); err != nil {
			return fmt.Errorf("启动HTTP服务器失败: %w", err)
		}
		return nil // HTTP server mode blocks, so we return here
	}

	if err := handleCustomTools(opt.ToolConfigPaths); err != nil {
		return fmt.Errorf("failed to process custom tools: %w", err)
	}

	// Initialize MCP client if requested
	var mcpManager *mcp.Manager
	if opt.MCPClient {
		var err error
		mcpManager, err = InitializeMCPClient()
		if err != nil {
			klog.Errorf("Failed to initialize MCP client: %v", err)
			os.Exit(1) // Fail fast instead of continuing with degraded functionality
		} else {
			klog.V(1).Info("MCP client initialization completed successfully")
		}
	}

	// 处理stdin输入（如果有的话）
	var hasInputData bool
	hasInputData, err = hasStdInData()
	if err != nil {
		return fmt.Errorf("failed to check if stdin has data: %w", err)
	}

	// 如果有stdin输入且没有指定查询，则使用stdin作为查询
	if hasInputData && opt.Query == "" {
		var stdinQuery string
		stdinQuery, err = resolveQueryInput(hasInputData, []string{})
		if err != nil {
			return fmt.Errorf("failed to resolve stdin input: %w", err)
		}
		opt.Query = stdinQuery
	}

	klog.Info("Application started", "pid", os.Getpid())

	var llmClient gollm.Client
	if opt.SkipVerifySSL {
		llmClient, err = gollm.NewClient(ctx, opt.ProviderID, gollm.WithSkipVerifySSL())
	} else {
		llmClient, err = gollm.NewClient(ctx, opt.ProviderID)
	}
	if err != nil {
		return fmt.Errorf("creating llm client: %w", err)
	}
	defer llmClient.Close()

	var recorder journal.Recorder
	if opt.TracePath != "" {
		var fileRecorder journal.Recorder
		fileRecorder, err = journal.NewFileRecorder(opt.TracePath)
		if err != nil {
			return fmt.Errorf("creating trace recorder: %w", err)
		}
		defer fileRecorder.Close()
		recorder = fileRecorder
	} else {
		// Ensure we always have a recorder, to avoid nil checks
		recorder = &journal.LogRecorder{}
		defer recorder.Close()
	}

	doc := ui.NewDocument()

	// 只使用终端UI，删除HTML UI支持
	// since stdin is already consumed, we use TTY for taking input from user
	useTTYForInput := hasInputData

	var userInterface ui.UI
	userInterface, err = ui.NewTerminalUI(doc, recorder, useTTYForInput)
	if err != nil {
		return err
	}

	// self-improving pipeline（可选）：失败 outcome → 自动转 lesson → 下次相关任务前注入 prompt。
	// 任一步出错时降级到关闭模式，不阻塞主流程。
	improvePipe, err := buildImprovePipeline(&opt)
	if err != nil {
		klog.Warningf("[improve] 构造失败，已降级关闭：%v", err)
		improvePipe = nil
	}

	toolRegistry := tools.Default()
	if improvePipe != nil {
		// 把 recall_lessons 元工具注册给 LLM（即便 store nil 也能注册，Run 返回 hint）
		toolRegistry.RegisterTool(tools.NewRecallLessonsTool(improvePipe.Lessons))
	}

	conversation := &agent.Conversation{
		Model:              opt.ModelID,
		Kubeconfig:         opt.KubeConfigPath,
		LLM:                llmClient,
		MaxIterations:      opt.MaxIterations,
		PromptTemplateFile: opt.PromptTemplateFilePath,
		ExtraPromptPaths:   opt.ExtraPromptPaths,
		Tools:              toolRegistry,
		Recorder:           recorder,
		RemoveWorkDir:      opt.RemoveWorkDir,
		SkipPermissions:    opt.SkipPermissions,
		EnableToolUseShim:  opt.EnableToolUseShim,
		StreamingOutput:    opt.StreamingOutput,
		MCPClientEnabled:   opt.MCPClient,
	}
	if improvePipe != nil {
		conversation.ImproveCapturer = improvePipe.Capturer
		conversation.ImproveLessons = improvePipe.Lessons
		conversation.ImproveRecallTopK = improvePipe.RecallTopK
	}

	err = conversation.Init(ctx, doc)
	if err != nil {
		return fmt.Errorf("starting conversation: %w", err)
	}
	defer conversation.Close()

	chatSession := session{
		model:        opt.ModelID,
		doc:          doc,
		ui:           userInterface,
		conversation: conversation,
		LLM:          llmClient,
		mcpManager:   mcpManager,
		outputFormat: opt.OutputFormat,
		quiet:        opt.Quiet,
	}

	// Prepare MCP server status blocks only when MCP client is enabled
	var mcpBlocks []ui.Block
	if opt.MCPClient {
		if blocks, err := GetMCPServerStatusWithClientMode(opt.MCPClient, mcpManager); err == nil && len(blocks) > 0 {
			header := ui.NewAgentTextBlock().WithText("\nMCP Server Status:")
			mcpBlocks = append(mcpBlocks, header)
			mcpBlocks = append(mcpBlocks, blocks...)

		} else if err != nil {
			klog.Warningf("Failed to retrieve MCP server status for REPL startup: %v", err)
		}
	}

	// 根据模式执行不同的逻辑
	if opt.Quiet || opt.Query != "" {
		// 非交互模式：直接处理查询并退出
		if opt.Query == "" {
			return fmt.Errorf("非交互模式需要提供查询内容")
		}
		return chatSession.answerQuery(ctx, opt.Query)
	}

	// 交互模式：启动REPL
	return chatSession.repl(ctx, "", mcpBlocks)
}

func handleCustomTools(toolConfigPaths []string) error {
	// resolve tool config paths, and then load and register custom tools from config files and dirs
	for _, path := range toolConfigPaths {
		pathWithPlaceholdersExpanded := path

		if strings.Contains(pathWithPlaceholdersExpanded, "{CONFIG}") {
			configDir, err := os.UserConfigDir()
			if err != nil {
				klog.Warningf("Failed to get user config directory for tools path %q: %v", path, err)
				continue
			}
			pathWithPlaceholdersExpanded = strings.ReplaceAll(pathWithPlaceholdersExpanded, "{CONFIG}", configDir)
		}

		if strings.Contains(pathWithPlaceholdersExpanded, "{HOME}") {
			homeDir, err := os.UserHomeDir()
			if err != nil {
				klog.Warningf("Failed to get user home directory for tools path %q: %v", path, err)
				continue
			}
			pathWithPlaceholdersExpanded = strings.ReplaceAll(pathWithPlaceholdersExpanded, "{HOME}", homeDir)
		}

		cleanedPath := filepath.Clean(pathWithPlaceholdersExpanded)

		klog.Infof("Attempting to load custom tools from processed path: %q (original value from config: %q)", cleanedPath, path)

		if err := tools.LoadAndRegisterCustomTools(cleanedPath); err != nil {
			if errors.Is(err, os.ErrNotExist) && !slices.Contains(defaultToolConfigPaths, path) {
				// user specified a directory that does not exist, we must error out
				return fmt.Errorf("custom tools directory not found (original value: %q, processed path: %q)", path, cleanedPath)
			} else {
				klog.Warningf("Failed to load or register custom tools (original value: %q, processed path: %q): %v", path, cleanedPath, err)
			}
		}
	}
	return nil
}

// session represents the user chat session (interactive/non-interactive both)
type session struct {
	model           string
	ui              ui.UI
	doc             *ui.Document
	conversation    *agent.Conversation
	availableModels []string
	LLM             gollm.Client
	mcpManager      *mcp.Manager
	outputFormat    string
	quiet           bool
}

// repl is a read-eval-print loop for the chat session.
func (s *session) repl(ctx context.Context, initialQuery string, initialBlocks []ui.Block) error {
	for _, block := range initialBlocks {
		s.doc.AddBlock(block)
	}
	query := initialQuery
	if query == "" {
		s.doc.AddBlock(ui.NewAgentTextBlock().WithText("Hey there, what can I help you with today?"))
	}
	for {
		if query == "" {
			input := ui.NewInputTextBlock()
			input.SetEditable(true)
			s.doc.AddBlock(input)

			userInput, err := input.Observable().Wait()
			if err != nil {
				if err == io.EOF {
					// Use hit control-D, or was piping and we reached the end of stdin.
					// Not a "big" problem
					return nil
				}
				return fmt.Errorf("reading input: %w", err)
			}
			query = strings.TrimSpace(userInput)
		}

		switch {
		case query == "":
			continue
		case query == "reset":
			err := s.conversation.Init(ctx, s.doc)
			if err != nil {
				return err
			}
		case query == "clear":
			s.ui.ClearScreen()
		case query == "exit" || query == "quit":
			// s.ui.RenderOutput(ctx, "Alright...bye.\n")
			return nil
		default:
			if err := s.answerQuery(ctx, query); err != nil {
				errorBlock := &ui.ErrorBlock{}
				errorBlock.SetText(fmt.Sprintf("Error: %v\n", err))
				s.doc.AddBlock(errorBlock)
			}
		}
		// Reset query to empty string so that we prompt for input again
		query = ""
	}
}

func (s *session) listModels(ctx context.Context) ([]string, error) {
	if s.availableModels == nil {
		modelNames, err := s.LLM.ListModels(ctx)
		if err != nil {
			return nil, fmt.Errorf("listing models: %w", err)
		}
		s.availableModels = modelNames
	}
	return s.availableModels, nil
}

func (s *session) answerQuery(ctx context.Context, query string) error {
	switch {
	case query == "model":
		return s.outputResult(fmt.Sprintf("Current model is `%s`", s.model))

	case query == "version":
		return s.outputResult(fmt.Sprintf("Version: `%s`", version))

	case query == "models":
		models, err := s.listModels(ctx)
		if err != nil {
			return fmt.Errorf("listing models: %w", err)
		}
		result := "Available models:\n"
		for _, model := range models {
			result += fmt.Sprintf("  - %s\n", model)
		}
		return s.outputResult(result)

	case query == "tools":
		if s.conversation == nil {
			return fmt.Errorf("listing tools: conversation is not initialized")
		}
		result := "Available tools:\n" + strings.Join(s.conversation.Tools.Names(), "\n")
		return s.outputResult(result)

	default:
		return s.conversation.RunOneRound(ctx, query)
	}
	return nil
}

// outputResult 根据输出格式和模式输出结果
func (s *session) outputResult(content string) error {
	if s.quiet {
		// 在quiet模式下直接输出到stdout
		switch s.outputFormat {
		case "json":
			result := map[string]string{"result": content}
			jsonBytes, err := json.MarshalIndent(result, "", "  ")
			if err != nil {
				return fmt.Errorf("marshaling to JSON: %w", err)
			}
			fmt.Println(string(jsonBytes))
		case "yaml":
			result := map[string]string{"result": content}
			yamlBytes, err := yaml.Marshal(result)
			if err != nil {
				return fmt.Errorf("marshaling to YAML: %w", err)
			}
			fmt.Print(string(yamlBytes))
		default: // text
			fmt.Println(content)
		}
	} else {
		// 在交互模式下添加到文档
		infoBlock := &ui.AgentTextBlock{}
		infoBlock.AppendText(content + "\n")
		s.doc.AddBlock(infoBlock)
	}
	return nil
}

// Redirect standard log output to our custom klog writer
// This is primarily to suppress warning messages from
// genai library https://github.com/googleapis/go-genai/blob/6ac4afc0168762dc3b7a4d940fc463cc1854f366/types.go#L1633
func redirectStdLogToKlog() {
	log.SetOutput(klogWriter{})

	// Disable standard log's prefixes (date, time, file info)
	// because klog will add its own more detailed prefix.
	log.SetFlags(0)
}

// Define a custom writer that forwards messages to klog.Warning
type klogWriter struct{}

// Implement the io.Writer interface
func (writer klogWriter) Write(data []byte) (n int, err error) {
	// We trim the trailing newline because klog adds its own.
	message := string(bytes.TrimSuffix(data, []byte("\n")))
	klog.Warning(message)
	return len(data), nil
}

func hasStdInData() (bool, error) {
	hasData := false

	stat, err := os.Stdin.Stat()
	if err != nil {
		return hasData, fmt.Errorf("checking stdin: %w", err)
	}
	hasData = (stat.Mode() & os.ModeCharDevice) == 0

	return hasData, nil
}

// resolveQueryInput determines the query input from positional args and/or stdin.
// It supports:
// - 1 positional arg only -> kubelet-wuhrai "get pods"
// - stdin only -> echo "get pods" | kubelet-wuhrai
// - 1 positional arg + stdin (combined) -> kubelet-wuhrai get <<< "pods" or kubelet-wuhrai "get" <<< "pods"
// As default no positional arg nor stdin
func resolveQueryInput(hasStdInData bool, args []string) (string, error) {
	switch {
	case len(args) == 1 && !hasStdInData:
		// Use argument directly
		return args[0], nil

	case len(args) == 1 && hasStdInData:
		// Combine arg + stdin
		var b strings.Builder
		b.WriteString(args[0])
		b.WriteString("\n")

		scanner := bufio.NewScanner(os.Stdin)
		for scanner.Scan() {
			b.WriteString(scanner.Text())
			b.WriteString("\n")
		}
		if err := scanner.Err(); err != nil {
			return "", fmt.Errorf("reading stdin: %w", err)
		}
		query := strings.TrimSpace(b.String())
		if query == "" {
			return "", fmt.Errorf("no query provided from stdin")
		}
		return query, nil

	case len(args) == 0 && hasStdInData:
		// Read stdin only
		b, err := io.ReadAll(os.Stdin)
		if err != nil {
			return "", fmt.Errorf("reading stdin: %w", err)
		}
		query := strings.TrimSpace(string(b))
		if query == "" {
			return "", fmt.Errorf("no query provided from stdin")
		}
		return query, nil

	default:
		// Case: No input at all — return empty string, no error
		return "", nil
	}
}

func resolveKubeConfigPath(opt *Options) error {
	switch {
	case opt.KubeConfigPath != "":
		// Already set from flag or viper env
	case os.Getenv("KUBECONFIG") != "":
		opt.KubeConfigPath = os.Getenv("KUBECONFIG")
	default:
		home, err := os.UserHomeDir()
		if err != nil {
			return fmt.Errorf("failed to get user home directory: %w", err)
		}
		opt.KubeConfigPath = filepath.Join(home, ".kube", "config")
	}

	// We resolve the kubeconfig path to an absolute path, so we can run kubectl from any working directory.
	if opt.KubeConfigPath != "" {
		p, err := filepath.Abs(opt.KubeConfigPath)
		if err != nil {
			return fmt.Errorf("failed to get absolute path for kubeconfig file %q: %w", opt.KubeConfigPath, err)
		}
		opt.KubeConfigPath = p
	}

	return nil
}

func startMCPServer(ctx context.Context, opt Options) error {
	workDir := filepath.Join(os.TempDir(), "kubelet-wuhrai-mcp")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return fmt.Errorf("error creating work directory: %w", err)
	}
	mcpServer, err := newKubectlMCPServer(ctx, opt.KubeConfigPath, tools.Default(), workDir, opt.ExternalTools)
	if err != nil {
		return fmt.Errorf("creating mcp server: %w", err)
	}
	return mcpServer.Serve(ctx)
}

// startHTTPServer starts the HTTP API server
func startHTTPServer(ctx context.Context, opt Options) error {
	klog.Infof("Starting HTTP server mode on %s:%d", opt.HTTPHost, opt.HTTPPort)

	// Set version information for handlers
	httpserver.SetVersionInfo(version, commit, date)

	// Create LLM client
	var llmClient gollm.Client
	var err error
	if opt.SkipVerifySSL {
		llmClient, err = gollm.NewClient(ctx, opt.ProviderID, gollm.WithSkipVerifySSL())
	} else {
		llmClient, err = gollm.NewClient(ctx, opt.ProviderID)
	}
	if err != nil {
		return fmt.Errorf("creating llm client: %w", err)
	}
	defer llmClient.Close()

	// Create recorder
	var recorder journal.Recorder
	if opt.TracePath != "" {
		var fileRecorder journal.Recorder
		fileRecorder, err = journal.NewFileRecorder(opt.TracePath)
		if err != nil {
			return fmt.Errorf("creating trace recorder: %w", err)
		}
		defer fileRecorder.Close()
		recorder = fileRecorder
	} else {
		recorder = &journal.LogRecorder{}
		defer recorder.Close()
	}

	// Create server configuration
	config := &httpserver.ServerConfig{
		Host:        opt.HTTPHost,
		Port:        opt.HTTPPort,
		Timeout:     30 * time.Second,
		TLSCertFile: opt.HTTPTLSCertFile,
		TLSKeyFile:  opt.HTTPTLSKeyFile,
		CORS: httpserver.CORSConfig{
			AllowedOrigins: []string{"*"},
			AllowedMethods: []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"},
			AllowedHeaders: []string{"Content-Type", "Authorization", "X-Requested-With"},
		},
	}

	// Create agent configuration
	agentConfig := &httpserver.AgentConfig{
		LLMClient:          llmClient,
		Model:              opt.ModelID,
		MaxIterations:      opt.MaxIterations,
		KubeConfigPath:     opt.KubeConfigPath,
		SkipPermissions:    opt.SkipPermissions,
		EnableToolUseShim:  opt.EnableToolUseShim,
		StreamingOutput:    opt.StreamingOutput,
		MCPClientEnabled:   opt.MCPClient,
		PromptTemplateFile: opt.PromptTemplateFilePath,
		ExtraPromptPaths:   opt.ExtraPromptPaths,
		RemoveWorkDir:      opt.RemoveWorkDir,
		Tools:              tools.Default(),
		Recorder:           recorder,
		HostsFile:          opt.HostsFile,
		SkillsDir:          opt.SkillsDir,
		SkillsSource:       opt.SkillsSource,
		SkillsCacheDir:     opt.SkillsCacheDir,
		MemoryDir:          opt.MemoryDir,
		NetworkDir:         opt.NetworkDir,
		CronFile:           opt.CronFile,
		SkillDiscoveryMode: opt.HTTPSkillDiscovery,
	}
	if opt.HTTPSkillDiscovery {
		klog.Infof("🧭 [SkillDiscovery] 已启用元工具模式：list_skills + invoke_skill")
	}

	// HTTP 鉴权配置：CLI 显式开启，或检测到环境变量后启用。
	if opt.HTTPAuthEnabled || opt.HTTPAPIKeysFile != "" || opt.HTTPOIDCIssuerURL != "" ||
		os.Getenv("KUBELET_WUHRAI_HTTP_API_KEYS_FILE") != "" || os.Getenv("KUBELET_WUHRAI_OIDC_ISSUER_URL") != "" {
		apiKeysFile := opt.HTTPAPIKeysFile
		if apiKeysFile == "" {
			apiKeysFile = os.Getenv("KUBELET_WUHRAI_HTTP_API_KEYS_FILE")
		}
		issuer := opt.HTTPOIDCIssuerURL
		if issuer == "" {
			issuer = os.Getenv("KUBELET_WUHRAI_OIDC_ISSUER_URL")
		}
		clientID := opt.HTTPOIDCClientID
		if clientID == "" {
			clientID = os.Getenv("KUBELET_WUHRAI_OIDC_CLIENT_ID")
		}
		agentConfig.AuthConfig = &httpserver.AuthConfig{
			Enabled:       true,
			APIKeysFile:   apiKeysFile,
			OIDCIssuerURL: issuer,
			OIDCClientID:  clientID,
		}
		klog.Infof("🔐 [Auth] HTTP API 鉴权已启用（apiKeysFile=%q oidc=%q）", apiKeysFile, issuer)
	} else {
		klog.Warning("⚠️  [Auth] HTTP API 鉴权未启用——仅适用于本地开发，请勿在生产环境裸奔")
	}

	// HTTP 限流配置：仅当 RPS > 0 时启用
	if opt.HTTPRateLimitRPS > 0 {
		burst := opt.HTTPRateLimitBurst
		if burst <= 0 {
			burst = int(opt.HTTPRateLimitRPS * 3)
			if burst < 1 {
				burst = 1
			}
		}
		agentConfig.RateLimitConfig = &httpserver.RateLimitConfig{
			RPS:   opt.HTTPRateLimitRPS,
			Burst: burst,
		}
		klog.Infof("🚦 [RateLimit] 已启用: rps=%.1f burst=%d", opt.HTTPRateLimitRPS, burst)
	}

	// 加载飞书机器人配置（从环境变量）
	if os.Getenv("LARK_APP_ID") != "" {
		larkConfig := lark.LoadFromEnv()
		if err := larkConfig.Validate(); err != nil {
			klog.Warningf("🤖 [Lark] 飞书配置验证失败，跳过: %v", err)
		} else {
			agentConfig.LarkConfig = larkConfig
			klog.Infof("🤖 [Lark] 飞书机器人配置已加载: AppID=%s", larkConfig.AppID)
		}
	}

	// 加载 Lark 异步审批配置（独立于主 Lark 配置；只要三个变量齐全即生效）
	if chatID := os.Getenv("LARK_APPROVAL_CHAT_ID"); chatID != "" {
		callbackBase := os.Getenv("LARK_APPROVAL_CALLBACK_BASE")
		token := os.Getenv("LARK_APPROVAL_TOKEN")
		if callbackBase == "" || token == "" {
			klog.Warning("🛡 [LarkApproval] LARK_APPROVAL_CHAT_ID 已设置，但 LARK_APPROVAL_CALLBACK_BASE / LARK_APPROVAL_TOKEN 缺失，跳过启用")
		} else {
			agentConfig.LarkApprovalConfig = &httpserver.LarkApprovalConfig{
				ChatID:          chatID,
				CallbackBaseURL: callbackBase,
				SharedToken:     token,
			}
			klog.Infof("🛡 [LarkApproval] 异步审批配置已加载: chat=%s callback=%s", chatID, callbackBase)
		}
	}

	// 加载微信机器人配置（从环境变量）
	if os.Getenv("WEIXIN_LLM_API_KEY") != "" || os.Getenv("WEIXIN_BOT_TOKEN") != "" {
		wxConfig := weixin.LoadFromEnv()
		if err := wxConfig.Validate(); err != nil {
			klog.Warningf("📱 [WeChat] 微信配置验证失败，跳过: %v", err)
		} else {
			agentConfig.WeixinConfig = wxConfig
			klog.Infof("📱 [WeChat] 微信机器人配置已加载 (hasToken=%v)", wxConfig.HasBotToken())
		}
	}

	// Create and start the server
	server := httpserver.NewServer(config, agentConfig)

	// self-improving pipeline 接入 HTTP server（每个 createConversation 都会拿到）。
	// 失败降级：buildImprovePipeline 返回错误时直接关掉该功能，不影响 HTTP server 启动。
	if improvePipe, err := buildImprovePipeline(&opt); err != nil {
		klog.Warningf("[improve] HTTP server 模式：构造失败已降级关闭：%v", err)
	} else if improvePipe != nil {
		baseDir := opt.ImproveDir
		if baseDir == "" {
			if h, e := os.UserHomeDir(); e == nil {
				baseDir = filepath.Join(h, ".kubelet-wuhrai", "improve")
			}
		}
		server.SetImprovePipeline(improvePipe.Capturer, improvePipe.Lessons, improvePipe.RecallTopK, baseDir)
		if improvePipe.AutoReflect != nil {
			server.SetImproveAutoReflectScheduler(improvePipe.AutoReflect)

			// 后期接线：auto-reflect 产新提案时推飞书卡片到 LarkConfig.TargetChatID
			// 仅当 lark client + chat id 都就绪时启用；前端 URL 可选（决定是否带跳转按钮）
			if larkCli := server.LarkClient(); larkCli != nil && agentConfig.LarkConfig != nil &&
				agentConfig.LarkConfig.TargetChatID != "" {
				notifier := buildLarkProposalNotifier(
					larkCli,
					agentConfig.LarkConfig.TargetChatID,
					opt.ImproveFrontendURL,
				)
				if notifier != nil {
					improvePipe.AutoReflect.SetOnNewProposals(notifier)
					klog.Infof("[improve] 🔔 auto-reflect 新提案 → 飞书通知已挂接 chat=%s frontend=%s",
						agentConfig.LarkConfig.TargetChatID, opt.ImproveFrontendURL)
				}
			}
		}
	}

	klog.Info("========================================")
	klog.Infof("🚀 kubelet-wuhrai HTTP API server starting on http://%s:%d", opt.HTTPHost, opt.HTTPPort)
	klog.Info("📋 Available endpoints:")
	klog.Info("  GET  /api/health  - Health check")
	klog.Info("  GET  /api/version - Version information")
	klog.Info("  POST /api/query   - Non-streaming query")
	klog.Info("  POST /api/stream  - Streaming query (SSE)")
	if agentConfig.LarkConfig != nil {
		klog.Info("  POST /api/lark/webhook - Feishu bot webhook")
		klog.Info("  GET  /api/lark/config  - Feishu bot config")
	}
	if agentConfig.LarkApprovalConfig != nil {
		klog.Info("  GET  /api/approvals/lark/respond - Lark async approval callback")
	}
	if agentConfig.WeixinConfig != nil {
		klog.Info("  📱 POST /api/weixin/qrcode        - WeChat QR login")
		klog.Info("  📱 GET  /api/weixin/qrcode/status  - WeChat QR status")
		klog.Info("  📱 GET  /api/weixin/config         - WeChat bot config")
	}
	klog.Info("✅ Dynamic provider switching enabled (DeepSeek, OpenAI, Qwen, Gemini)")
	klog.Info("========================================")

	return server.StartWithGracefulShutdown()
}
