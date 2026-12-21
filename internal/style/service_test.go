package style

import (
	"context"
	"strings"
	"testing"

	"matrix/internal/domain"
	"matrix/internal/llm"
)

func TestPresetsAndDefaultSpec(t *testing.T) {
	presets := ListPresets()
	if len(presets) < 3 {
		t.Fatalf("期望至少 3 套预置企业风格样板，实际 %d", len(presets))
	}
	st := domain.ProjectStyle{
		PresetID:       "modern_workspace",
		BrandColor:     "#059669",
		Density:        "compact",
		PreferenceNote: "所有删除必须弹窗确认，避免多余卡片装饰",
	}
	spec := DefaultCompiledSpec("订单中心", st)
	for _, want := range []string{"#059669", "订单中心", "组件复用", "所有删除必须弹窗确认"} {
		if !strings.Contains(spec, want) {
			t.Errorf("默认编译规范缺少关键内容 %q", want)
		}
	}
	res := CompileWithAI(context.Background(), nil, llm.ChatRequest{ProviderType: "mock"}, "订单中心", []string{"TypeScript"}, st, "按钮不要太圆")
	if !strings.Contains(res.PreferenceNote, "按钮不要太圆") {
		t.Errorf("大白话微调未合并进 PreferenceNote: %s", res.PreferenceNote)
	}
	if strings.TrimSpace(res.StyleSummary) == "" {
		t.Error("StyleSummary 不应为空")
	}
}
