// Package sysenv 提供子进程环境变量清洗：剥离平台密钥、数据库连接串等敏感变量，
// 避免 AI 生成的命令、MCP stdio 进程或本地沙箱读取控制面机密。
package sysenv

import (
	"os"
	"strings"
)

// sensitiveEnvPrefixes 列出绝不能透传给子进程的环境变量前缀。
var sensitiveEnvPrefixes = []string{
	"MATRIX_",
	"PG",
	"DATABASE_URL",
	"SQL_",
	"REDIS_",
	"AWS_",
	"AZURE_",
	"GCP_",
	"GOOGLE_",
	"OPENAI_",
	"ANTHROPIC_",
	"GEMINI_",
	"MINIO_",
	"S3_",
	"SMTP_",
}

// sensitiveEnvFragments 列出变量名中包含即视为敏感的关键词。
var sensitiveEnvFragments = []string{
	"SECRET",
	"TOKEN",
	"PASSWORD",
	"PASSWD",
	"API_KEY",
	"APIKEY",
	"CREDENTIAL",
	"PRIVATE_KEY",
	"MASTER_KEY",
}

// IsSensitiveKey 判断环境变量名（大小写不敏感）是否属于敏感信息。
func IsSensitiveKey(key string) bool {
	upper := strings.ToUpper(strings.TrimSpace(key))
	if upper == "" {
		return true
	}
	for _, prefix := range sensitiveEnvPrefixes {
		if strings.HasPrefix(upper, prefix) {
			return true
		}
	}
	for _, fragment := range sensitiveEnvFragments {
		if strings.Contains(upper, fragment) {
			return true
		}
	}
	return false
}

// SanitizedEnviron 返回剥离敏感变量后的当前进程环境，仅保留 PATH/HOME 等基础运行环境。
func SanitizedEnviron() []string {
	raw := os.Environ()
	out := make([]string, 0, len(raw))
	for _, kv := range raw {
		key, _, _ := strings.Cut(kv, "=")
		if IsSensitiveKey(key) {
			continue
		}
		out = append(out, kv)
	}
	return out
}
