// Package cloud 实现远程云端沙箱 HTTP 网关驱动（适配 E2B / Fly Machines / Kubernetes Pod Runner）。
package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"pine/internal/sandbox"
)

// Driver 通过标准 REST API 调度远程云端沙箱集群。
type Driver struct {
	baseURL    string
	token      string
	httpClient *http.Client
}

// NewDriver 创建云端沙箱驱动，默认读取 PINE_CLOUD_SANDBOX_URL 与 PINE_CLOUD_SANDBOX_TOKEN。
func NewDriver() *Driver {
	return &Driver{
		baseURL:    strings.TrimRight(os.Getenv("PINE_CLOUD_SANDBOX_URL"), "/"),
		token:      os.Getenv("PINE_CLOUD_SANDBOX_TOKEN"),
		httpClient: &http.Client{Timeout: 60 * time.Second},
	}
}

// Name 返回驱动标识。
func (d *Driver) Name() string { return "cloud" }

func (d *Driver) doJSON(ctx context.Context, method, path string, reqBody, out any) error {
	if d.baseURL == "" {
		return fmt.Errorf("未配置云端沙箱网关地址 PINE_CLOUD_SANDBOX_URL")
	}
	var bodyReader *bytes.Reader
	if reqBody != nil {
		b, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(b)
	} else {
		bodyReader = bytes.NewReader(nil)
	}
	req, err := http.NewRequestWithContext(ctx, method, d.baseURL+path, bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if d.token != "" {
		req.Header.Set("Authorization", "Bearer "+d.token)
	}
	resp, err := d.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("请求云端沙箱网关失败: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("云端沙箱网关返回错误状态码: %d", resp.StatusCode)
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

// Create 调用云端沙箱网关创建新的隔离沙箱实例。
func (d *Driver) Create(ctx context.Context, spec sandbox.CreateSpec) (*sandbox.Instance, error) {
	var inst sandbox.Instance
	if err := d.doJSON(ctx, http.MethodPost, "/v1/sandboxes", spec, &inst); err != nil {
		return nil, err
	}
	if inst.ID == "" {
		inst.ID = spec.SandboxID
	}
	inst.Driver = d.Name()
	return &inst, nil
}

// Exists 探测云端沙箱实例是否仍存活。
func (d *Driver) Exists(ctx context.Context, id string) (bool, error) {
	if id == "" || d.baseURL == "" {
		return false, nil
	}
	var res struct {
		Status string `json:"status"`
	}
	if err := d.doJSON(ctx, http.MethodGet, "/v1/sandboxes/"+url.PathEscape(id), nil, &res); err != nil {
		return false, nil
	}
	return res.Status == "" || res.Status == "running", nil
}

// Exec 在指定云端沙箱实例内执行命令并返回标准输出与退出码。
func (d *Driver) Exec(ctx context.Context, id string, cmd sandbox.ExecCmd, onOutput func(string, string)) (*sandbox.ExecResult, error) {
	var res sandbox.ExecResult
	if err := d.doJSON(ctx, http.MethodPost, "/v1/sandboxes/"+url.PathEscape(id)+"/exec", cmd, &res); err != nil {
		return nil, err
	}
	if onOutput != nil {
		if res.Stdout != "" {
			onOutput("stdout", res.Stdout)
		}
		if res.Stderr != "" {
			onOutput("stderr", res.Stderr)
		}
	}
	return &res, nil
}

// ReadFile 从云端沙箱工作区安全读取指定相对路径的文件内容。
func (d *Driver) ReadFile(ctx context.Context, id, relPath string) ([]byte, error) {
	safe, err := sandbox.SafeRelPath(relPath)
	if err != nil {
		return nil, err
	}
	var res struct {
		Content []byte `json:"content"`
	}
	if err := d.doJSON(ctx, http.MethodGet, "/v1/sandboxes/"+url.PathEscape(id)+"/files?path="+url.QueryEscape(safe), nil, &res); err != nil {
		return nil, err
	}
	return res.Content, nil
}

// WriteFile 向云端沙箱工作区指定相对路径写入文件内容。
func (d *Driver) WriteFile(ctx context.Context, id, relPath string, data []byte) error {
	safe, err := sandbox.SafeRelPath(relPath)
	if err != nil {
		return err
	}
	return d.doJSON(ctx, http.MethodPut, "/v1/sandboxes/"+url.PathEscape(id)+"/files", map[string]any{
		"path":    safe,
		"content": data,
	}, nil)
}

// ListFiles 列出云端沙箱工作区指定目录下的文件与子目录条目。
func (d *Driver) ListFiles(ctx context.Context, id, relDir string) ([]sandbox.FileEntry, error) {
	var res []sandbox.FileEntry
	if err := d.doJSON(ctx, http.MethodGet, "/v1/sandboxes/"+url.PathEscape(id)+"/files/list?dir="+url.QueryEscape(relDir), nil, &res); err != nil {
		return nil, err
	}
	return res, nil
}

// StartApp 在云端沙箱内启动应用预览服务并返回内部访问地址。
func (d *Driver) StartApp(ctx context.Context, id string, spec sandbox.StartAppSpec) (string, error) {
	var res struct {
		InternalURL string `json:"internal_url"`
	}
	if err := d.doJSON(ctx, http.MethodPost, "/v1/sandboxes/"+url.PathEscape(id)+"/start-app", spec, &res); err != nil {
		return "", err
	}
	return res.InternalURL, nil
}

// Destroy 销毁指定云端沙箱实例并释放远程资源。
func (d *Driver) Destroy(ctx context.Context, id string) error {
	return d.doJSON(ctx, http.MethodDelete, "/v1/sandboxes/"+url.PathEscape(id), nil, nil)
}
