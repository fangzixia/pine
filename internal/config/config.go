// Package config 负责从环境变量加载控制面与工作节点的运行配置。
package config

import (
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"strings"

	"matrix/internal/storage"
)

// Config 定义服务运行所需的全部配置项。
type Config struct {
	Version           string   // 当前构建版本号
	Slot              string   // 当前运行槽位（blue / green / local）
	Environment       string   // 运行环境：production | development（默认 production，生产禁用 local 沙箱）
	Mode              string   // 运行模式：all | api | worker | proxy
	ListenAddr        string   // 主 HTTP 服务监听地址
	PreviewBaseDomain string   // 预览泛域名基础域（如 preview.matrix.local 或 lvh.me）
	DatabaseURL       string   // PostgreSQL 连接字符串（必填）
	MasterKeyHex      string   // 32 字节 AES-256-GCM 主密钥（64 位十六进制，必填）
	SandboxDriver     string   // 沙箱驱动：docker | local（默认 docker；生产环境禁用 local）
	WorkerConcurrency int      // 后台队列并发度
	SystemAdminEmails []string // 系统管理员引导邮箱名单（逗号分隔），命中的已有/新注册账号自动授予 system_admin

	PublicBaseURL string // 对外可访问的控制台基础地址，用于拼接激活/重置密码等邮件链接
	SMTPHost      string // SMTP 服务器主机；为空时邮件仅输出到服务端日志（开发/未配置环境）
	SMTPPort      int    // SMTP 端口（默认 587，STARTTLS）
	SMTPUsername  string // SMTP 认证用户名（可选）
	SMTPPassword  string // SMTP 认证密码（可选）
	SMTPFrom      string // 发件人地址（默认 AI 研发平台 <no-reply@platform.local>）
}

// IsProduction 返回当前是否为生产环境（local 沙箱等高风险能力仅允许在开发环境启用）。
func (c Config) IsProduction() bool {
	return !strings.EqualFold(strings.TrimSpace(c.Environment), "development")
}

// Load 从环境变量读取并校验服务配置，同时初始化业务持久化数据目录（MATRIX_DATA_DIR / 平台默认根目录）。
func Load(ctx context.Context) (Config, error) {
	cfg := Config{
		Version:           envOr("MATRIX_VERSION", "v0.1.0"),
		Slot:              envOr("MATRIX_SLOT", "blue"),
		Environment:       strings.ToLower(envOr("MATRIX_ENV", "production")),
		Mode:              strings.ToLower(envOr("MATRIX_MODE", "all")),
		ListenAddr:        envOr("MATRIX_LISTEN_ADDR", ":8080"),
		PreviewBaseDomain: envOr("MATRIX_PREVIEW_BASE_DOMAIN", "lvh.me:8080"),
		DatabaseURL:       strings.TrimSpace(os.Getenv("MATRIX_DATABASE_URL")),
		MasterKeyHex:      strings.TrimSpace(os.Getenv("MATRIX_MASTER_KEY")),
		SandboxDriver:     strings.ToLower(envOr("MATRIX_SANDBOX_DRIVER", "docker")),
		WorkerConcurrency: envIntOr("MATRIX_WORKER_CONCURRENCY", 2),
		SystemAdminEmails: parseEmailList(os.Getenv("MATRIX_SYSTEM_ADMIN_EMAILS")),

		PublicBaseURL: strings.TrimRight(envOr("MATRIX_PUBLIC_BASE_URL", "http://localhost:8080"), "/"),
		SMTPHost:      strings.TrimSpace(os.Getenv("MATRIX_SMTP_HOST")),
		SMTPPort:      envIntOr("MATRIX_SMTP_PORT", 587),
		SMTPUsername:  strings.TrimSpace(os.Getenv("MATRIX_SMTP_USERNAME")),
		SMTPPassword:  os.Getenv("MATRIX_SMTP_PASSWORD"),
		SMTPFrom:      envOr("MATRIX_SMTP_FROM", "AI 研发平台 <no-reply@platform.local>"),
	}

	if cfg.DatabaseURL == "" {
		return Config{}, fmt.Errorf("未设置 MATRIX_DATABASE_URL，请配置 PostgreSQL 连接字符串")
	}

	// 主密钥必须由部署方显式提供：禁止静默生成进程内随机密钥，否则重启后已加密的密钥库全部无法解密。
	if cfg.MasterKeyHex == "" {
		return Config{}, fmt.Errorf("未设置 MATRIX_MASTER_KEY，请提供 64 位十六进制（32 字节）主密钥")
	}

	if _, err := hex.DecodeString(cfg.MasterKeyHex); err != nil || len(cfg.MasterKeyHex) != 64 {
		return Config{}, fmt.Errorf("MATRIX_MASTER_KEY 必须是 64 位十六进制字符串（32 字节）")
	}

	switch cfg.Environment {
	case "production", "development":
	default:
		return Config{}, fmt.Errorf("不支持的 MATRIX_ENV: %s（可选 production / development）", cfg.Environment)
	}

	switch cfg.Mode {
	case "all", "api", "worker", "proxy":
	default:
		return Config{}, fmt.Errorf("不支持的 MATRIX_MODE: %s", cfg.Mode)
	}

	switch cfg.SandboxDriver {
	case "docker", "local":
	default:
		return Config{}, fmt.Errorf("不支持的 MATRIX_SANDBOX_DRIVER: %s", cfg.SandboxDriver)
	}
	if cfg.SandboxDriver == "local" && cfg.IsProduction() {
		return Config{}, fmt.Errorf("生产环境禁止使用 local 沙箱驱动（AI 生成的命令会直接在控制面宿主机执行）；请改用 docker，或仅在开发环境显式设置 MATRIX_ENV=development")
	}

	// 持久化数据目录必须可创建且可写：启动前校验失败直接终止，避免运行期业务数据无落盘位置。
	if err := storage.Ensure(ctx); err != nil {
		return Config{}, fmt.Errorf("初始化持久化数据目录（MATRIX_DATA_DIR）失败: %w", err)
	}

	return cfg, nil
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envIntOr(key string, fallback int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return fallback
	}
	return n
}

func parseEmailList(raw string) []string {
	var out []string
	seen := map[string]bool{}
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ';' || r == '\n' }) {
		email := strings.ToLower(strings.TrimSpace(part))
		if email == "" || seen[email] {
			continue
		}
		seen[email] = true
		out = append(out, email)
	}
	return out
}
