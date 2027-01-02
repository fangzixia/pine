// Package engine 定义 Pine 五大平级系统 AI 引擎（builtin / codex / antigravity / codebuddy / cursor）的统一契约、
// 沙箱执行骨架（含双向 stdin 与 Steer 纠偏）与无副作用驱动注册表；各引擎实现位于独立子包中。
package engine

import (
	"context"
	"net/http"
	"strings"
	"time"

	"pine/internal/apperr"
	"pine/internal/domain"
	"pine/internal/llm"
	"pine/internal/sandbox"
)

// MCPServerConfig 描述单次系统引擎执行需要挂载的 MCP 外部工具服务（凭据已解密，仅在隔离沙箱内使用）。
type MCPServerConfig struct {
	Name           string
	Transport      string // streamable_http | sse | stdio
	EndpointURL    string
	AuthHeaderName string
	AuthHeaderVal  string
	Command        string
	Args           []string
	Env            map[string]string
}

// Config 描述系统级 AI 引擎的统一配置：
// builtin（Pine 自研内置 Harness）、codex（OpenAI Codex）、antigravity（Google Antigravity）、
// codebuddy（CodeBuddy Code）与 cursor（Cursor）五者平级，可互相替换。
type Config struct {
	// Type 为系统 AI 引擎类型：builtin | codex | antigravity | codebuddy | cursor。
	Type string
	// AuthMode 为引擎认证方式：
	// - codex: oauth | api_key | azure
	// - antigravity: oauth_bundle | adc | api_key
	// - codebuddy: api_key | auth_token
	// - cursor: api_key
	AuthMode string
	// CredentialsPayload 为解密后的敏感凭据内容（仅在执行期间临时注入隔离环境并立即销毁）。
	CredentialsPayload string
	// Model 为可选覆盖模型名称，留空使用引擎默认模型（Azure OpenAI 模式下对应部署名 Deployment Name）。
	Model string
	// BaseURL 为 Codex（api_key/azure）或 CodeBuddy（cloudhosted/selfhosted）模式下的企业服务端点地址。
	BaseURL string
	// OpenAIOrg 为 Codex api_key 模式可选绑定的 OpenAI Organization ID（OPENAI_ORGANIZATION）。
	OpenAIOrg string
	// OpenAIProject 为 Codex api_key 模式可选绑定的 OpenAI Project ID（OPENAI_PROJECT）。
	OpenAIProject string
	// AzureAPIVersion 为 Codex azure 模式可选的 api-version 查询参数（使用 GA /openai/v1 端点时留空）。
	AzureAPIVersion string
	// GCPProject 为 Antigravity ADC 模式使用的 Google Cloud Project ID（留空时自动从 ADC JSON 提取）。
	GCPProject string
	// GCPLocation 为 Antigravity ADC 模式使用的多区域端点：global | us | eu（默认 global）。
	GCPLocation string
	// CodeBuddyInternetEnv 为 CodeBuddy Code 运行环境：internal（国内版）| global（海外版）| cloudhosted | selfhosted | ioa。
	CodeBuddyInternetEnv string
	// ReasoningEffort 为引擎推理/思考深度覆盖：codex/codebuddy 支持 low|medium|high，antigravity 支持 low|medium|high|max，留空使用默认。
	ReasoningEffort string
	// MCPServers 为当前组织与项目启用的外部 MCP 工具服务清单（全引擎共享）。
	MCPServers []MCPServerConfig
}

// EffectiveType 返回规范化后的系统 AI 引擎类型（默认 builtin）。
func (c Config) EffectiveType() string {
	if norm := domain.NormalizeSystemEngine(c.Type); norm != "" {
		return norm
	}
	return domain.SystemEngineBuiltin
}

// IsExternal 判断当前系统 AI 引擎是否为独立外部 CLI 运行时（codex / antigravity / codebuddy / cursor）。
func (c Config) IsExternal() bool {
	t := c.EffectiveType()
	return t == domain.SystemEngineCodex ||
		t == domain.SystemEngineAntigravity ||
		t == domain.SystemEngineCodeBuddy ||
		t == domain.SystemEngineCursor
}

// IsReady 判断当前系统 AI 引擎是否已具备可执行凭据（内置引擎看 LLM 渠道，外部引擎看托管凭据）。
func (c Config) IsReady(llmReq llm.ChatRequest) bool {
	if c.IsExternal() {
		return strings.TrimSpace(c.CredentialsPayload) != ""
	}
	return strings.TrimSpace(llmReq.ProviderType) != "" && !strings.EqualFold(llmReq.ProviderType, "mock")
}

// DisplayLabel 返回面向界面与日志的系统引擎名称。
func (c Config) DisplayLabel() string {
	switch c.EffectiveType() {
	case domain.SystemEngineCodex:
		return "OpenAI Codex"
	case domain.SystemEngineAntigravity:
		return "Google Antigravity"
	case domain.SystemEngineCodeBuddy:
		return "CodeBuddy Code"
	case domain.SystemEngineCursor:
		return "Grok Build"
	default:
		return "Pine 内置 Harness"
	}
}

// Event 表示引擎在执行期间向控制面推送的实时过程事件。
type Event struct {
	Kind          string
	ToolName      string
	Text          string
	AgentID       string
	ParentAgentID string
	Meta          map[string]any
}

// SteerProvider 返回用户运行中注入的待处理纠偏指令列表（读取后清空）。
type SteerProvider func() []string

// AttachmentFile 表示单次任务需要同步至沙箱的多模态参考附件（如设计稿图片、报错截图）。
type AttachmentFile struct {
	Name          string
	MimeType      string
	Kind          string
	ContentBase64 string
}

// RunOpts 描述单次统一引擎调用的任务上下文、权限模式、实时 Steer 与可选引擎扩展参数。
type RunOpts struct {
	Prompt        string
	ReadOnly      bool
	Timeout       time.Duration
	SteerProvider SteerProvider
	OnEvent       func(Event)
	OnTodosUpdate func([]domain.AgentTodo)
	// ResumeSessionID 可选：外部引擎跨轮次续跑时传入上一轮持久化的原生会话/线程 ID。
	ResumeSessionID string
	// SystemAppendix 可选：稳定的项目规范/约束文本（支持 --append-system-prompt 的引擎优先走系统级注入）。
	SystemAppendix string
	// Attachments 可选：需要落盘至沙箱临时目录供引擎直接读取的多模态附件（图片等）。
	Attachments []AttachmentFile
	// Builtin 供 Pine 自研内置引擎（internal/engine/builtin）接收白盒会话规格（*builtin.RunSpec）；
	// 外部 CLI 引擎忽略该字段，避免引擎契约反向依赖内置 Harness 细节。
	Builtin any
}

// RunResult 汇总系统引擎单次执行的输出文本、轮次、工具调用数、Token 用量、文件变更、外部会话 ID 与停止原因。
type RunResult struct {
	Output          string
	Turns           int
	ToolCalls       int
	TokenInput      int64
	CachedTokens    int64
	TokenOutput     int64
	LastInputTokens int64
	StopReason      string // completed | suspended | canceled | timeout
	SessionID       string // 外部系统引擎原生会话/线程 ID，用于跨轮次持久化续跑
	FileChanges     []domain.FileChange
	// BuiltinMeta 供 Pine 自研内置引擎回传白盒会话扩展信息（*builtin.RunMeta）。
	BuiltinMeta any
}

// Driver 定义单个系统 AI 引擎（内置或外部）的统一驱动接口。
type Driver interface {
	// Name 返回与 domain.SystemEngine* 对齐的规范引擎标识。
	Name() string
	// DisplayName 返回面向日志与错误提示的引擎展示名称。
	DisplayName() string
	// Run 在统一执行环境中运行任务并返回结构化结果。
	Run(ctx context.Context, env *ExecEnv, cfg Config, opts RunOpts) (*RunResult, error)
}

// Registry 管理全部已注册的系统 AI 引擎驱动（实例注入，无包级全局状态或 init 副作用）。
type Registry struct {
	drivers map[string]Driver
}

// NewRegistry 创建系统引擎注册表并注册给定驱动集合（含 builtin 与各外部引擎）。
func NewRegistry(drivers ...Driver) *Registry {
	r := &Registry{
		drivers: make(map[string]Driver, len(drivers)),
	}
	for _, d := range drivers {
		if d == nil {
			continue
		}
		if name := domain.NormalizeSystemEngine(d.Name()); name != "" {
			r.drivers[name] = d
		}
	}
	return r
}

// Driver 按引擎标识查找已注册驱动。
func (r *Registry) Driver(name string) (Driver, error) {
	norm := domain.NormalizeSystemEngine(name)
	if r != nil && norm != "" {
		if d, ok := r.drivers[norm]; ok {
			return d, nil
		}
	}
	return nil, apperr.New(http.StatusBadRequest, "UNSUPPORTED_SYSTEM_ENGINE", "不支持的系统 AI 引擎："+strings.TrimSpace(name))
}

// Run 统一调度指定系统 AI 引擎执行任务，并在结束时自动回收驱动按需创建的沙箱临时目录。
func (r *Registry) Run(
	ctx context.Context,
	gw *llm.Gateway,
	sbx sandbox.Provider,
	sandboxID string,
	cfg Config,
	opts RunOpts,
) (*RunResult, error) {
	drv, err := r.Driver(cfg.EffectiveType())
	if err != nil {
		return nil, err
	}

	emit := func(ev Event) {
		if opts.OnEvent != nil && strings.TrimSpace(ev.Text) != "" {
			opts.OnEvent(ev)
		}
	}

	start := time.Now()
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 20 * time.Minute
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	env := &ExecEnv{
		Gateway:   gw,
		Sandbox:   sbx,
		SandboxID: sandboxID,
		Start:     start,
		Emit:      emit,
		OnTodos:   opts.OnTodosUpdate,
	}
	defer env.Cleanup(ctx)

	return drv.Run(runCtx, env, cfg, opts)
}
