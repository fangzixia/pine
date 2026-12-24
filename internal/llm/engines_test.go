package llm

import (
	"testing"

	"matrix/internal/domain"
)

func TestSelectPlatformEngine(t *testing.T) {
	engines := []domain.AIEngine{
		{ID: "e1", Code: "standard", Tier: "standard", Model: "gpt-4o-mini", BaseURL: "https://api.openai.com/v1", ApiKeyEnv: "TEST_ENGINE_STANDARD_KEY", Enabled: true, SortOrder: 1},
		{ID: "e2", Code: "enhanced", Tier: "enhanced", Model: "gpt-4o", BaseURL: "https://api.openai.com/v1", ApiKeyEnv: "TEST_ENGINE_ENHANCED_KEY", Enabled: true, SortOrder: 2},
		{ID: "e3", Code: "disabled", Tier: "enhanced", Model: "gpt-4o", ApiKeyEnv: "TEST_ENGINE_DISABLED_KEY", Enabled: false, SortOrder: 0},
	}
	t.Setenv("TEST_ENGINE_STANDARD_KEY", "sk-standard")
	t.Setenv("TEST_ENGINE_ENHANCED_KEY", "sk-enhanced")
	t.Setenv("TEST_ENGINE_DISABLED_KEY", "sk-disabled")

	// 日常任务优先标准档引擎。
	engine, key, ok := SelectPlatformEngine(engines, "standard")
	if !ok || engine.Code != "standard" || key != "sk-standard" {
		t.Fatalf("standard selection = (%s, %s, %v), want standard/sk-standard/true", engine.Code, key, ok)
	}

	// 复杂编码任务优先增强档引擎。
	engine, key, ok = SelectPlatformEngine(engines, "enhanced")
	if !ok || engine.Code != "enhanced" || key != "sk-enhanced" {
		t.Fatalf("enhanced selection = (%s, %s, %v), want enhanced/sk-enhanced/true", engine.Code, key, ok)
	}

	// 增强引擎未配置密钥时自动回退到其它已启用引擎（且绝不选中已禁用引擎）。
	t.Setenv("TEST_ENGINE_ENHANCED_KEY", "")
	engine, _, ok = SelectPlatformEngine(engines, "enhanced")
	if !ok || engine.Code != "standard" {
		t.Fatalf("fallback selection = (%s, %v), want standard/true", engine.Code, ok)
	}

	// 支持通过环境变量覆盖引擎地址与模型（便于接入代理或切换模型版本）。
	t.Setenv("MATRIX_ENGINE_STANDARD_BASE_URL", "https://proxy.example.com/v1")
	t.Setenv("MATRIX_ENGINE_STANDARD_MODEL", "gpt-4.1-mini")
	engine, _, ok = SelectPlatformEngine(engines, "standard")
	if !ok || engine.BaseURL != "https://proxy.example.com/v1" || engine.Model != "gpt-4.1-mini" {
		t.Fatalf("env override not applied: %+v", engine)
	}

	// 全部引擎均未配置密钥时返回不可用。
	t.Setenv("TEST_ENGINE_STANDARD_KEY", "")
	if _, _, ok := SelectPlatformEngine(engines, "enhanced"); ok {
		t.Fatal("expected no available engine when all keys are empty")
	}
}
