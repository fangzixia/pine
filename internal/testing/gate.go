// Package testing 实现沙箱自动化验收门禁（构建、单测、基线保护检查、健康探活与 Playwright E2E）。
package testing

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"matrix/internal/domain"
	"matrix/internal/sandbox"
)

// GateSpec 描述门禁执行所需的项目命令与探活参数。
type GateSpec struct {
	SandboxID  string
	BuildCmd   string
	TestCmd    string
	E2ECmd     string
	StartCmd   string
	AppPort    int
	HealthPath string
	Changed    []domain.FileChange
}

// GateReport 汇总自动化门禁各步骤执行结果。
type GateReport struct {
	Passed      bool           `json:"passed"`
	BuildOK     bool           `json:"build_ok"`
	TestOK      bool           `json:"test_ok"`
	BaselineOK  bool           `json:"baseline_ok"`
	HealthOK    bool           `json:"health_ok"`
	E2EOK       bool           `json:"e2e_ok"`
	PreviewURL  string         `json:"preview_url"`
	ErrorOutput string         `json:"error_output,omitempty"`
	Details     map[string]any `json:"details"`
}

// Gate 执行沙箱内全链路自动化验收检查。
type Gate struct{}

// NewGate 创建自动化门禁执行器。
func NewGate() *Gate { return &Gate{} }

// Run 按顺序执行基线保护校验、构建、测试、启动探活与 E2E。
func (g *Gate) Run(ctx context.Context, sbx sandbox.Provider, spec GateSpec, onLog func(kind, text string)) (*GateReport, error) {
	report := &GateReport{BaselineOK: true, Details: map[string]any{}}

	// 基线保护：禁止 AI 修改 tests/baseline/ 下的受保护测试文件。
	for _, fc := range spec.Changed {
		if len(fc.Path) >= 15 && fc.Path[:15] == "tests/baseline/" {
			report.BaselineOK = false
			report.ErrorOutput = fmt.Sprintf("检测到受保护基线测试被修改: %s", fc.Path)
			return report, nil
		}
	}

	if spec.BuildCmd != "" {
		if onLog != nil {
			onLog("cmd", "$ "+spec.BuildCmd)
		}
		res, err := sbx.Exec(ctx, spec.SandboxID, sandbox.ExecCmd{Command: spec.BuildCmd}, nil)
		if err != nil || res.ExitCode != 0 {
			report.ErrorOutput = fmt.Sprintf("构建失败: %v %s", err, resStderr(res))
			return report, nil
		}
	}
	report.BuildOK = true

	if spec.TestCmd != "" {
		if onLog != nil {
			onLog("cmd", "$ "+spec.TestCmd)
		}
		res, err := sbx.Exec(ctx, spec.SandboxID, sandbox.ExecCmd{Command: spec.TestCmd}, nil)
		if err != nil || res.ExitCode != 0 {
			report.ErrorOutput = fmt.Sprintf("测试门禁失败: %v %s", err, resStderr(res))
			return report, nil
		}
	}
	report.TestOK = true

	if spec.StartCmd != "" {
		endpoint, err := sbx.StartApp(ctx, spec.SandboxID, sandbox.StartAppSpec{
			StartCmd:   spec.StartCmd,
			AppPort:    spec.AppPort,
			HealthPath: spec.HealthPath,
		})
		if err != nil {
			report.ErrorOutput = "启动预览服务失败: " + err.Error()
			return report, nil
		}
		report.PreviewURL = endpoint
		if spec.HealthPath != "" {
			if err := waitHealthy(ctx, endpoint+spec.HealthPath, 10*time.Second); err != nil {
				report.ErrorOutput = "预览服务健康探活失败: " + err.Error()
				return report, nil
			}
		}
	}
	report.HealthOK = true

	if spec.E2ECmd != "" {
		if onLog != nil {
			onLog("cmd", "$ "+spec.E2ECmd)
		}
		res, err := sbx.Exec(ctx, spec.SandboxID, sandbox.ExecCmd{Command: spec.E2ECmd}, nil)
		if err != nil || res.ExitCode != 0 {
			report.ErrorOutput = fmt.Sprintf("E2E 测试失败: %v %s", err, resStderr(res))
			return report, nil
		}
	}
	report.E2EOK = true
	report.Passed = true
	return report, nil
}

func resStderr(res *sandbox.ExecResult) string {
	if res == nil {
		return ""
	}
	return res.Stderr + "\n" + res.Stdout
}

func waitHealthy(ctx context.Context, targetURL string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 2 * time.Second}
	for time.Now().Before(deadline) {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		resp, err := client.Do(req)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	return fmt.Errorf("健康检查超时: %s", targetURL)
}
