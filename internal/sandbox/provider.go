// Package sandbox 定义可插拔沙箱执行环境抽象接口与多驱动生命周期管理器。
package sandbox

import (
	"context"
	"fmt"
	"io/fs"
	"time"

	"pine/internal/domain"
)

// ProjectAntigravityHomeDir 是沙箱容器内挂载项目级持久化 Antigravity 实例卷的标准路径：
// 不同项目挂载各自独立的 Docker 卷实现物理隔离；同一项目同时运行多个需求时复用同一个实例卷。
const ProjectAntigravityHomeDir = "/opt/pine-agy-home"

// ProjectCodexHomeDir 是沙箱容器内挂载项目级持久化 OpenAI Codex 实例卷的标准路径：
// 不同项目挂载各自独立的 Docker 卷实现物理隔离；同一项目同时运行多个需求时复用同一个实例卷。
const ProjectCodexHomeDir = "/opt/pine-codex-home"

// CreateSpec 描述创建一个隔离沙箱所需的配置与资源依赖。
type CreateSpec struct {
	SandboxID      string
	OrganizationID string
	ProjectID      string
	EnvironmentID  string
	RequirementID  string
	Repositories   []domain.ProjectRepository
	Branch         string
	RuntimeImage   string
	Resources      []domain.ProjectResource
	EnvVars        map[string]string
	// OnProgress 用于在创建沙箱期间实时上报镜像拉取、派生镜像构建与 Sidecar 启动进度（可选）。
	OnProgress func(kind, text string)
}

// Instance 表示已创建并可交互的沙箱实例元数据。
type Instance struct {
	ID               string    `json:"id"`
	Driver           string    `json:"driver"`
	ExternalID       string    `json:"external_id"`
	WorkDir          string    `json:"work_dir"`
	Status           string    `json:"status"`
	InternalEndpoint string    `json:"internal_endpoint"`
	StartedAt        time.Time `json:"started_at"`
}

// ExecCmd 描述在沙箱内执行的一条命令。
type ExecCmd struct {
	Command string
	WorkDir string
	Env     map[string]string
	Timeout time.Duration
}

// ExecResult 记录命令执行的退出码与标准输出/错误。
type ExecResult struct {
	ExitCode int           `json:"exit_code"`
	Stdout   string        `json:"stdout"`
	Stderr   string        `json:"stderr"`
	Duration time.Duration `json:"duration"`
}

// StartAppSpec 描述在沙箱中启动预览 Web 应用的命令与健康检查路径。
type StartAppSpec struct {
	StartCmd   string
	AppPort    int
	HealthPath string
	Env        map[string]string
}

// FileEntry 表示沙箱工作目录中的文件或目录条目。
type FileEntry struct {
	Path  string `json:"path"`
	IsDir bool   `json:"is_dir"`
	Size  int64  `json:"size"`
}

// Provider 定义所有沙箱驱动（Docker / Cloud）必须实现的统一契约。
type Provider interface {
	Name() string
	Create(ctx context.Context, spec CreateSpec) (*Instance, error)
	Exists(ctx context.Context, id string) (bool, error)
	Exec(ctx context.Context, id string, cmd ExecCmd, onOutput func(stream, chunk string)) (*ExecResult, error)
	ReadFile(ctx context.Context, id, relPath string) ([]byte, error)
	WriteFile(ctx context.Context, id, relPath string, data []byte) error
	ListFiles(ctx context.Context, id, relDir string) ([]FileEntry, error)
	StartApp(ctx context.Context, id string, spec StartAppSpec) (internalURL string, err error)
	Destroy(ctx context.Context, id string) error
}

// EndpointResolver 为可选能力接口：将沙箱内监听端口解析为控制面可直接访问的 HTTP 基地址，供无头浏览器截图与预览代理使用。
type EndpointResolver interface {
	ResolveEndpoint(ctx context.Context, id string, port int) (string, error)
}

// Manager 封装沙箱驱动注册与统一生命周期调度。
type Manager struct {
	drivers       map[string]Provider
	defaultDriver string
}

// NewManager 创建沙箱管理器并指定默认驱动名。
func NewManager(defaultDriver string, providers ...Provider) *Manager {
	m := &Manager{
		drivers:       make(map[string]Provider, len(providers)),
		defaultDriver: defaultDriver,
	}
	for _, p := range providers {
		m.drivers[p.Name()] = p
	}
	return m
}

// Driver 根据名称获取沙箱驱动，未指定时使用默认驱动。
func (m *Manager) Driver(name string) (Provider, error) {
	if name == "" {
		name = m.defaultDriver
	}
	p, ok := m.drivers[name]
	if !ok {
		return nil, fmt.Errorf("未注册沙箱驱动: %s", name)
	}
	return p, nil
}

// SafeRelPath 校验并规范化沙箱内相对路径，防止路径穿越攻击。
func SafeRelPath(rel string) (string, error) {
	if rel == "" || rel == "." {
		return ".", nil
	}
	if !fs.ValidPath(rel) {
		return "", fmt.Errorf("非法沙箱路径: %s", rel)
	}
	return rel, nil
}
