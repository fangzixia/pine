// Package mcp 基于官方 github.com/modelcontextprotocol/go-sdk 实现标准 MCP 客户端、
// Streamable HTTP / SSE / Owner 受控 Stdio 传输、Tools & Resources 发现与单次运行会话复用池。
package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"pine/internal/domain"
	"pine/internal/engine/builtin/harness"
	"pine/internal/llm"
	"pine/internal/netguard"
	"pine/internal/sysenv"
)

const (
	mcpToolCallTimeout       = 60 * time.Second
	deferredMCPToolThreshold = 12 // 当所有已连接 MCP Server 工具总数超过该阈值时，切换为延迟加载 + tool_search 按需激活
)

// Credentials 表示经 AES-256-GCM 密钥库解密后的 MCP 运行期敏感凭据（绝不落明文或回显前端）。
type Credentials struct {
	AuthHeader string            `json:"auth_header,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
}

// ParseCredentials 解析加密密钥库中存储的 MCP 凭据 JSON（兼容纯文本 Authorization 头）。
func ParseCredentials(raw string) Credentials {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return Credentials{}
	}
	var c Credentials
	if json.Unmarshal([]byte(trimmed), &c) == nil && (c.AuthHeader != "" || len(c.Env) > 0) {
		return c
	}
	return Credentials{AuthHeader: trimmed}
}

// Client 封装官方 go-sdk MCP Client 工厂与能力探测逻辑。
type Client struct {
	impl *sdkmcp.Implementation
}

// NewClient 创建基于官方 go-sdk 的 MCP 客户端实例。
func NewClient() *Client {
	return &Client{
		impl: &sdkmcp.Implementation{
			Name:    "pine-control-plane",
			Version: "1.0.0",
		},
	}
}

// headerRoundTripper 为 Streamable HTTP / SSE 请求注入解密后的认证请求头。
type headerRoundTripper struct {
	base       http.RoundTripper
	headerName string
	headerVal  string
}

func (rt *headerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	if rt.headerName != "" && rt.headerVal != "" {
		clone.Header.Set(rt.headerName, rt.headerVal)
	}
	return rt.base.RoundTrip(clone)
}

func buildHTTPClient(authHeader string) *http.Client {
	base := netguard.NewTransport(netguard.AllowPrivate())
	h := strings.TrimSpace(authHeader)
	if h == "" {
		return &http.Client{Timeout: 30 * time.Second, Transport: base}
	}
	name := "Authorization"
	val := h
	if k, v, ok := strings.Cut(h, ":"); ok {
		name = strings.TrimSpace(k)
		val = strings.TrimSpace(v)
	}
	return &http.Client{
		Timeout: 30 * time.Second,
		Transport: &headerRoundTripper{
			base:       base,
			headerName: name,
			headerVal:  val,
		},
	}
}

func buildTransport(srv domain.MCPServer, creds Credentials) (sdkmcp.Transport, error) {
	transport := strings.ToLower(strings.TrimSpace(srv.Transport))
	if transport == "" || transport == "http_jsonrpc" {
		transport = "streamable_http"
	}
	authHeader := creds.AuthHeader
	if authHeader == "" {
		authHeader = srv.AuthHeader
	}

	switch transport {
	case "streamable_http":
		if strings.TrimSpace(srv.EndpointURL) == "" {
			return nil, fmt.Errorf("streamable HTTP 模式缺少 endpoint_url")
		}
		return &sdkmcp.StreamableClientTransport{
			Endpoint:             strings.TrimSpace(srv.EndpointURL),
			HTTPClient:           buildHTTPClient(authHeader),
			DisableStandaloneSSE: true,
		}, nil

	case "sse":
		if strings.TrimSpace(srv.EndpointURL) == "" {
			return nil, fmt.Errorf("sse 模式缺少 endpoint_url")
		}
		return &sdkmcp.SSEClientTransport{
			Endpoint:   strings.TrimSpace(srv.EndpointURL),
			HTTPClient: buildHTTPClient(authHeader),
		}, nil

	case "stdio":
		// 生产环境默认禁止在控制面宿主机直接拉起租户配置的 Stdio 进程，防止多租户宿主机逃逸与越权读取 PINE_DATA_DIR。
		if !netguard.AllowPrivate() && !strings.EqualFold(strings.TrimSpace(os.Getenv("PINE_ALLOW_HOST_STDIO_MCP")), "true") {
			return nil, fmt.Errorf("多租户生产环境默认禁用宿主机 Stdio MCP（需显式设置 PINE_ALLOW_HOST_STDIO_MCP=true 方可启用）")
		}
		cmdName := strings.TrimSpace(srv.Command)
		if cmdName == "" {
			return nil, fmt.Errorf("stdio 模式缺少可执行命令 command")
		}
		cmd := exec.Command(cmdName, srv.Args...)
		// stdio 模式在控制面宿主机直接启动子进程，必须剥离 PINE_*/密钥/数据库连接等敏感环境变量，
		// 仅保留基础运行环境与用户在 MCP 凭证中显式配置的变量。
		env := sysenv.SanitizedEnviron()
		for k, v := range creds.Env {
			if strings.TrimSpace(k) != "" {
				env = append(env, k+"="+v)
			}
		}
		cmd.Env = env
		return &sdkmcp.CommandTransport{
			Command:           cmd,
			TerminateDuration: 3 * time.Second,
		}, nil

	default:
		return nil, fmt.Errorf("不支持的 MCP 传输协议: %s", srv.Transport)
	}
}

// connect 使用官方 go-sdk 完成完整 MCP 握手并建立可复用的 ClientSession。
func (c *Client) connect(ctx context.Context, srv domain.MCPServer, creds Credentials) (*sdkmcp.ClientSession, error) {
	t, err := buildTransport(srv, creds)
	if err != nil {
		return nil, err
	}
	sdkClient := sdkmcp.NewClient(c.impl, nil)
	session, err := sdkClient.Connect(ctx, t, nil)
	if err != nil {
		return nil, fmt.Errorf("连接 MCP Server (%s) 失败: %w", srv.Name, err)
	}
	return session, nil
}

// Discover 建立官方 MCP 会话并分页拉取远端全部 Tools 与 Resources 元信息。
func (c *Client) Discover(ctx context.Context, srv domain.MCPServer, creds Credentials) ([]domain.MCPToolMeta, []domain.MCPResourceMeta, error) {
	session, err := c.connect(ctx, srv, creds)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = session.Close() }()

	tools := make([]domain.MCPToolMeta, 0)
	for tool, iterErr := range session.Tools(ctx, nil) {
		if iterErr != nil {
			return nil, nil, fmt.Errorf("拉取 MCP Tools 失败: %w", iterErr)
		}
		var schema map[string]any
		if tool.InputSchema != nil {
			if raw, merr := json.Marshal(tool.InputSchema); merr == nil {
				_ = json.Unmarshal(raw, &schema)
			}
		}
		tools = append(tools, domain.MCPToolMeta{
			Name:         tool.Name,
			Description:  tool.Description,
			InputSchema:  schema,
			ReadOnlyHint: tool.Annotations != nil && tool.Annotations.ReadOnlyHint,
		})
	}

	resources := make([]domain.MCPResourceMeta, 0)
	// 部分 MCP Server 仅实现 Tools 而不实现 Resources，读取失败时容错忽略。
	for res, iterErr := range session.Resources(ctx, nil) {
		if iterErr != nil {
			break
		}
		resources = append(resources, domain.MCPResourceMeta{
			URI:         res.URI,
			Name:        res.Name,
			Description: res.Description,
			MimeType:    res.MIMEType,
		})
	}
	return tools, resources, nil
}

type activeSession struct {
	server    domain.MCPServer
	session   *sdkmcp.ClientSession
	tools     []domain.MCPToolMeta
	resources []domain.MCPResourceMeta
}

// SessionPool 管理单次 Agent 运行生命周期内的全部活跃 MCP ClientSession（跨轮复用，运行结束统一释放）。
type SessionPool struct {
	mu       sync.Mutex
	sessions []*activeSession
	byName   map[string]*activeSession
}

// OpenPool 为一批已启用的 MCP Server 建立长连接会话池；单个服务连接失败不会阻断其余服务与主流程。
func (c *Client) OpenPool(ctx context.Context, servers []domain.MCPServer, credsByServerID map[string]Credentials) *SessionPool {
	pool := &SessionPool{
		byName: make(map[string]*activeSession),
	}
	for _, srv := range servers {
		if !srv.Enabled {
			continue
		}
		creds := credsByServerID[srv.ID]
		connCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		sess, err := c.connect(connCtx, srv, creds)
		cancel()
		if err != nil {
			continue
		}
		tools := srv.CachedTools
		if len(tools) == 0 {
			listCtx, listCancel := context.WithTimeout(ctx, 20*time.Second)
			for t, iterErr := range sess.Tools(listCtx, nil) {
				if iterErr != nil {
					break
				}
				var schema map[string]any
				if t.InputSchema != nil {
					if raw, merr := json.Marshal(t.InputSchema); merr == nil {
						_ = json.Unmarshal(raw, &schema)
					}
				}
				tools = append(tools, domain.MCPToolMeta{
					Name:         t.Name,
					Description:  t.Description,
					InputSchema:  schema,
					ReadOnlyHint: t.Annotations != nil && t.Annotations.ReadOnlyHint,
				})
			}
			listCancel()
		}
		resources := srv.CachedResources
		if len(resources) == 0 {
			resCtx, resCancel := context.WithTimeout(ctx, 20*time.Second)
			for r, iterErr := range sess.Resources(resCtx, nil) {
				if iterErr != nil {
					break
				}
				resources = append(resources, domain.MCPResourceMeta{
					URI:         r.URI,
					Name:        r.Name,
					Description: r.Description,
					MimeType:    r.MIMEType,
				})
			}
			resCancel()
		}
		as := &activeSession{
			server:    srv,
			session:   sess,
			tools:     tools,
			resources: resources,
		}
		pool.sessions = append(pool.sessions, as)
		pool.byName[sanitizeMCPName(srv.Name)] = as
	}
	return pool
}

// Close 优雅关闭池中所有 MCP ClientSession（包含自动终止 Stdio 子进程）。
func (p *SessionPool) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, as := range p.sessions {
		if as.session != nil {
			_ = as.session.Close()
		}
	}
	p.sessions = nil
	clear(p.byName)
}

// RegisterIntoHarness 将会话池中所有已连接 MCP Server 的 Tools 与 Resources 读取原语注册到 Thin Harness。
// 当外部 MCP 工具总数超过阈值时，自动以 Deferred 模式注册并启用 tool_search，避免 Schema 膨胀与工具路由劣化。
func (p *SessionPool) RegisterIntoHarness(reg *harness.Registry) int {
	if p == nil || reg == nil || len(p.sessions) == 0 {
		return 0
	}
	totalMCPTools := 0
	for _, as := range p.sessions {
		totalMCPTools += len(as.tools)
	}
	deferTools := totalMCPTools > deferredMCPToolThreshold

	count := 0
	hasResources := false

	for _, as := range p.sessions {
		prefix := sanitizeMCPName(as.server.Name)
		if len(as.resources) > 0 {
			hasResources = true
		}
		for _, tool := range as.tools {
			active := as
			targetTool := tool
			fullName := fmt.Sprintf("mcp_%s_%s", prefix, sanitizeMCPName(tool.Name))
			params := targetTool.InputSchema
			if len(params) == 0 {
				params = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			// 仅当远端 MCP 显式声明 ReadOnlyHint=true 时才允许并发与被只读子 Agent 继承；
			// 未声明时保守按非只读串行处理，防止写/删型外部工具越权或并发脏写。
			reg.Register(harness.Tool{
				ReadOnly:   targetTool.ReadOnlyHint,
				Deferred:   deferTools,
				SearchHint: fmt.Sprintf("mcp %s %s", active.server.Name, targetTool.Name),
				Def: llm.ToolDef{
					Name:        fullName,
					Description: fmt.Sprintf("[MCP:%s] %s", active.server.Name, targetTool.Description),
					Parameters:  params,
				},
				Execute: func(ctx context.Context, args map[string]any, emit func(harness.Event)) harness.ToolResult {
					emit(harness.Event{
						Kind: "info",
						Text: fmt.Sprintf("调用 MCP 工具 %s/%s", active.server.Name, targetTool.Name),
					})
					callCtx, cancel := context.WithTimeout(ctx, mcpToolCallTimeout)
					defer cancel()
					res, err := active.session.CallTool(callCtx, &sdkmcp.CallToolParams{
						Name:      targetTool.Name,
						Arguments: args,
					})
					if err != nil {
						return harness.ToolResult{Output: "MCP 调用失败: " + err.Error(), IsError: true}
					}
					text, images := formatCallToolResult(res)
					return harness.ToolResult{Output: text, Images: images, IsError: res.IsError}
				},
			})
			count++
		}
	}

	if hasResources {
		reg.Register(harness.Tool{
			ReadOnly: true,
			Def: llm.ToolDef{
				Name:        "mcp_read_resource",
				Description: "读取已连接 MCP Server 暴露的外部文档/设计稿资源内容（传入 server 名称与 uri）",
				Parameters: map[string]any{
					"type":     "object",
					"required": []string{"server", "uri"},
					"properties": map[string]any{
						"server": map[string]any{"type": "string", "description": "MCP Server 名称"},
						"uri":    map[string]any{"type": "string", "description": "资源 URI"},
					},
				},
			},
			Execute: func(ctx context.Context, args map[string]any, emit func(harness.Event)) harness.ToolResult {
				srvName, _ := args["server"].(string)
				uri, _ := args["uri"].(string)
				as, ok := p.byName[sanitizeMCPName(srvName)]
				if !ok {
					return harness.ToolResult{Output: "未找到已连接的 MCP Server: " + srvName, IsError: true}
				}
				emit(harness.Event{Kind: "read", Text: fmt.Sprintf("读取 MCP 资源 %s (%s)", uri, as.server.Name)})
				callCtx, cancel := context.WithTimeout(ctx, mcpToolCallTimeout)
				defer cancel()
				res, err := as.session.ReadResource(callCtx, &sdkmcp.ReadResourceParams{URI: uri})
				if err != nil {
					return harness.ToolResult{Output: "读取 MCP 资源失败: " + err.Error(), IsError: true}
				}
				var sb strings.Builder
				for _, item := range res.Contents {
					if item.Text != "" {
						if sb.Len() > 0 {
							sb.WriteString("\n")
						}
						sb.WriteString(item.Text)
					} else if len(item.Blob) > 0 {
						fmt.Fprintf(&sb, "[二进制资源 %s, %d bytes]\n", item.MIMEType, len(item.Blob))
					}
				}
				return harness.ToolResult{Output: sb.String()}
			},
		})
		count++
	}
	if deferTools {
		reg.RegisterToolSearchTool()
	}
	return count
}

func formatCallToolResult(res *sdkmcp.CallToolResult) (string, []llm.ImagePart) {
	if res == nil {
		return "", nil
	}
	var sb strings.Builder
	var images []llm.ImagePart
	for _, c := range res.Content {
		switch v := c.(type) {
		case *sdkmcp.TextContent:
			if v.Text != "" {
				if sb.Len() > 0 {
					sb.WriteString("\n")
				}
				sb.WriteString(v.Text)
			}
		case *sdkmcp.ImageContent:
			if len(v.Data) > 0 {
				mime := strings.TrimSpace(v.MIMEType)
				if mime == "" {
					mime = "image/png"
				}
				images = append(images, llm.ImagePart{
					MimeType:   mime,
					DataBase64: base64.StdEncoding.EncodeToString(v.Data),
				})
				if sb.Len() > 0 {
					sb.WriteString("\n")
				}
				fmt.Fprintf(&sb, "[MCP 返回图片：%s，%d 字节]", mime, len(v.Data))
			}
		case *sdkmcp.EmbeddedResource:
			if v.Resource != nil && v.Resource.Text != "" {
				if sb.Len() > 0 {
					sb.WriteString("\n")
				}
				sb.WriteString(v.Resource.Text)
			}
		default:
			if raw, err := json.Marshal(c); err == nil {
				if sb.Len() > 0 {
					sb.WriteString("\n")
				}
				sb.Write(raw)
			}
		}
	}
	if sb.Len() == 0 && res.StructuredContent != nil {
		if raw, err := json.Marshal(res.StructuredContent); err == nil {
			sb.Write(raw)
		}
	}
	return sb.String(), images
}

func sanitizeMCPName(s string) string {
	var sb strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			sb.WriteRune(r)
		} else {
			sb.WriteByte('_')
		}
	}
	out := strings.Trim(sb.String(), "_")
	if out == "" {
		return "tool"
	}
	return out
}
