package llm

import (
	"os"
	"strings"

	"matrix/internal/domain"
)

// SelectPlatformEngine 从平台引擎目录中选择一个可用引擎。
// preferTier 为期望档位（standard / enhanced），不存在时自动回退到其它已启用引擎。
// 引擎密钥不落库，从引擎的 api_key_env 指向的环境变量读取；可用 MATRIX_ENGINE_<CODE>_BASE_URL / _MODEL 覆盖地址与模型。
func SelectPlatformEngine(engines []domain.AIEngine, preferTier string) (domain.AIEngine, string, bool) {
	ordered := make([]domain.AIEngine, 0, len(engines))
	for _, engine := range engines {
		if engine.Enabled {
			ordered = append(ordered, engine)
		}
	}
	// 稳定排序：优先匹配档位，其次按 sort_order。
	for i := 1; i < len(ordered); i++ {
		for j := i; j > 0 && engineLess(ordered[j], ordered[j-1], preferTier); j-- {
			ordered[j], ordered[j-1] = ordered[j-1], ordered[j]
		}
	}
	for _, engine := range ordered {
		keyEnv := strings.TrimSpace(engine.ApiKeyEnv)
		if keyEnv == "" {
			keyEnv = "MATRIX_ENGINE_" + envCode(engine.Code) + "_API_KEY"
		}
		apiKey := strings.TrimSpace(os.Getenv(keyEnv))
		if apiKey == "" {
			continue
		}
		prefix := "MATRIX_ENGINE_" + envCode(engine.Code) + "_"
		if v := strings.TrimSpace(os.Getenv(prefix + "BASE_URL")); v != "" {
			engine.BaseURL = v
		}
		if v := strings.TrimSpace(os.Getenv(prefix + "MODEL")); v != "" {
			engine.Model = v
		}
		return engine, apiKey, true
	}
	return domain.AIEngine{}, "", false
}

func engineLess(a, b domain.AIEngine, preferTier string) bool {
	aPreferred := preferTier != "" && a.Tier == preferTier
	bPreferred := preferTier != "" && b.Tier == preferTier
	if aPreferred != bPreferred {
		return aPreferred
	}
	return a.SortOrder < b.SortOrder
}

func envCode(code string) string {
	return strings.ToUpper(strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(code), "-", "_"), ".", "_"))
}
