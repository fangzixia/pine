package domain

import "time"

// RequirementAttachment 表示需求单挂载的多模态附件（参考截图、原型图、PRD 文档）。
type RequirementAttachment struct {
	ID             string    `json:"id"`
	OrganizationID string    `json:"organization_id"`
	RequirementID  string    `json:"requirement_id"`
	Name           string    `json:"name"`
	MimeType       string    `json:"mime_type"`
	Kind           string    `json:"kind"` // image | mockup | prd | doc
	SizeBytes      int64     `json:"size_bytes"`
	ContentBase64  string    `json:"content_base64,omitempty"`
	ExtractedText  string    `json:"extracted_text,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

// PreviewAnnotation 表示业务人员在实时预览页面上点选/圈选元素后提交的可视化修改标注。
type PreviewAnnotation struct {
	ID             string    `json:"id"`
	OrganizationID string    `json:"organization_id"`
	ProjectID      string    `json:"project_id"`
	RequirementID  string    `json:"requirement_id"`
	Selector       string    `json:"selector"`
	ElementLabel   string    `json:"element_label"`
	PageURL        string    `json:"page_url"`
	PosX           float64   `json:"pos_x"`
	PosY           float64   `json:"pos_y"`
	Comment        string    `json:"comment"`
	Status         string    `json:"status"` // open | applied | resolved
	CreatedBy      string    `json:"created_by"`
	CreatedAt      time.Time `json:"created_at"`
}

// PreviewShareLink 表示免登录外部只读预览分享链接。
type PreviewShareLink struct {
	ID             string    `json:"id"`
	OrganizationID string    `json:"organization_id"`
	ProjectID      string    `json:"project_id"`
	RequirementID  string    `json:"requirement_id,omitempty"`
	SandboxID      string    `json:"sandbox_id,omitempty"`
	Token          string    `json:"token"`
	Label          string    `json:"label"`
	ExpiresAt      time.Time `json:"expires_at"`
	CreatedBy      string    `json:"created_by"`
	CreatedAt      time.Time `json:"created_at"`
}

// Notification 表示一条组织级站内异步通知消息。
type Notification struct {
	ID             string    `json:"id"`
	OrganizationID string    `json:"organization_id"`
	UserID         string    `json:"user_id,omitempty"`
	Kind           string    `json:"kind"` // ai_waiting | review_ready | deploy_succeeded | deploy_failed | system
	Title          string    `json:"title"`
	Body           string    `json:"body"`
	RefType        string    `json:"ref_type,omitempty"`
	RefID          string    `json:"ref_id,omitempty"`
	IsRead         bool      `json:"is_read"`
	CreatedAt      time.Time `json:"created_at"`
}

// NotificationChannel 表示组织级外部通知渠道配置（飞书、钉钉、企微、Slack、Webhook）。
type NotificationChannel struct {
	ID                 string     `json:"id"`
	OrganizationID     string     `json:"organization_id"`
	ChannelType        string     `json:"channel_type"` // feishu | dingtalk | wecom | slack | webhook
	Name               string     `json:"name"`
	WebhookURL         string     `json:"webhook_url"`
	Events             []string   `json:"events"`
	Enabled            bool       `json:"enabled"`
	LastDeliveryStatus string     `json:"last_delivery_status,omitempty"` // succeeded | failed | ""
	LastDeliveryAt     *time.Time `json:"last_delivery_at,omitempty"`
	LastDeliveryError  string     `json:"last_delivery_error,omitempty"`
	CreatedAt          time.Time  `json:"created_at"`
}

// AgentMemory 表示 AI 自主维护的双层长期记忆主题（项目级与组织级）。
// 常驻上下文仅暴露紧凑的 topic_key/title/summary 索引，详细 content_markdown 由智能体按需读取。
type AgentMemory struct {
	ID                  string     `json:"id"`
	OrganizationID      string     `json:"organization_id"`
	ScopeType           string     `json:"scope_type"` // project | org
	ProjectID           string     `json:"project_id,omitempty"`
	TopicKey            string     `json:"topic_key"`
	Title               string     `json:"title"`
	Summary             string     `json:"summary"`
	ContentMarkdown     string     `json:"content_markdown"`
	ScopePhases         []string   `json:"scope_phases,omitempty"`
	Confidence          float64    `json:"confidence"`
	HitCount            int        `json:"hit_count"`
	LastUsedAt          *time.Time `json:"last_used_at,omitempty"`
	SourceRequirementID string     `json:"source_requirement_id,omitempty"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

// ProjectDomain 表示项目绑定的子域名或自定义域名及自动 HTTPS 状态。
type ProjectDomain struct {
	ID                string     `json:"id"`
	OrganizationID    string     `json:"organization_id"`
	ProjectID         string     `json:"project_id"`
	EnvironmentID     string     `json:"environment_id,omitempty"`
	Hostname          string     `json:"hostname"`
	TLSMode           string     `json:"tls_mode"` // auto_https | manual | http
	Status            string     `json:"status"`   // pending_dns | active | error
	TargetUpstream    string     `json:"target_upstream"`
	VerificationToken string     `json:"verification_token,omitempty"`
	VerifiedAt        *time.Time `json:"verified_at,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
}

// AuditLog 表示不可变的组织级操作审计日志记录。
type AuditLog struct {
	ID             string         `json:"id"`
	OrganizationID string         `json:"organization_id"`
	ActorUserID    string         `json:"actor_user_id"`
	ActorEmail     string         `json:"actor_email"`
	Action         string         `json:"action"`
	ResourceType   string         `json:"resource_type"`
	ResourceID     string         `json:"resource_id"`
	Summary        string         `json:"summary"`
	Metadata       map[string]any `json:"metadata,omitempty"`
	CreatedAt      time.Time      `json:"created_at"`
}

// MCPToolMeta 表示从远端 MCP Server 自动发现的工具元信息。
type MCPToolMeta struct {
	Name         string         `json:"name"`
	Description  string         `json:"description"`
	InputSchema  map[string]any `json:"input_schema,omitempty"`
	ReadOnlyHint bool           `json:"read_only_hint,omitempty"` // 对应 MCP ToolAnnotations.ReadOnlyHint；未声明时默认 false 保守按写工具串行处理
}

// MCPResourceMeta 表示从远端 MCP Server 自动发现的资源元信息。
type MCPResourceMeta struct {
	URI         string `json:"uri"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	MimeType    string `json:"mime_type,omitempty"`
}

// MCPServer 表示组织或项目级 MCP（Model Context Protocol）外部工具服务配置。
type MCPServer struct {
	ID              string            `json:"id"`
	OrganizationID  string            `json:"organization_id"`
	ProjectID       string            `json:"project_id,omitempty"`
	Name            string            `json:"name"`
	Transport       string            `json:"transport"` // streamable_http | sse | stdio
	EndpointURL     string            `json:"endpoint_url,omitempty"`
	Command         string            `json:"command,omitempty"`
	Args            []string          `json:"args,omitempty"`
	SecretID        string            `json:"secret_id,omitempty"`
	HasSecret       bool              `json:"has_secret"`
	AuthHeader      string            `json:"-"` // 兼容旧字段，绝不回显给前端
	Enabled         bool              `json:"enabled"`
	CachedTools     []MCPToolMeta     `json:"cached_tools"`
	CachedResources []MCPResourceMeta `json:"cached_resources"`
	LastCheckedAt   *time.Time        `json:"last_checked_at,omitempty"`
	CreatedAt       time.Time         `json:"created_at"`
}
