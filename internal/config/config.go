// Package config 负责从环境变量加载控制面与工作节点的运行配置。
package config

import (
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"strings"

	"pine/internal/storage"
)

// Config 定义服务运行所需的全部配置项。
type Config struct {
	Version           string   // 当前构建版本号
	Slot              string   // 当前运行槽位（blue / green / local）
	Environment       string   // 运行环境：production | development（默认 production）
	Mode              string   // 运行模式：all | api | worker | proxy
	ListenAddr        string   // 主 HTTP 服务监听地址
	PreviewBaseDomain string   // 预览泛域名基础域（如 localhost:8080 或 preview.pine.example.com）
	AppBaseDomain     string   // 托管应用独立泛域名基础域（可选，如 apps.pine.example.com；本地回环默认使用 <slug>.localhost）
	DatabaseURL       string   // PostgreSQL 连接字符串（必填）
	MasterKeyHex      string   // 32 字节 AES-256-GCM 主密钥（64 位十六进制，必填）
	SandboxDriver     string   // 沙箱驱动：docker | cloud（默认 docker）
	WorkerConcurrency int      // 后台队列并发度
	SystemAdminEmails []string // 系统管理员引导邮箱名单（逗号分隔），命中的已有/新注册账号自动授予 system_admin

	PublicBaseURL string // 对外可访问的控制台基础地址，用于拼接激活/重置密码等邮件链接
	SMTPHost      string // SMTP 服务器主机；为空时邮件仅输出到服务端日志（开发/未配置环境）
	SMTPPort      int    // SMTP 端口（默认 587，STARTTLS）
	SMTPUsername  string // SMTP 认证用户名（可选）
	SMTPPassword  string // SMTP 认证密码（可选）
	SMTPFrom      string // 发件人地址（默认 Pine AI 研发平台 <no-reply@pine.local>）
}

// IsProduction 返回当前是否为生产环境。
func (c Config) IsProduction() bool {
	return !strings.EqualFold(strings.TrimSpace(c.Environment), "development")
}

// Load 从环境变量读取并校验服务配置，同时初始化业务持久化数据目录（PINE_DATA_DIR / 平台默认根目录）。
func Load(ctx context.Context) (Config, error) {
	cfg := Config{
		Version:           envOr("PINE_VERSION", "v0.1.0"),
		Slot:              envOr("PINE_SLOT", "blue"),
		Environment:       strings.ToLower(envOr("PINE_ENV", "production")),
		Mode:              strings.ToLower(envOr("PINE_MODE", "all")),
		ListenAddr:        envOr("PINE_LISTEN_ADDR", ":8080"),
		PreviewBaseDomain: envOr("PINE_PREVIEW_BASE_DOMAIN", "localhost:8080"),
		AppBaseDomain:     strings.Trim(strings.ToLower(strings.TrimSpace(os.Getenv("PINE_APP_BASE_DOMAIN"))), "."),
		DatabaseURL:       strings.TrimSpace(os.Getenv("PINE_DATABASE_URL")),
		MasterKeyHex:      strings.TrimSpace(os.Getenv("PINE_MASTER_KEY")),
		SandboxDriver:     strings.ToLower(envOr("PINE_SANDBOX_DRIVER", "docker")),
		WorkerConcurrency: envIntOr("PINE_WORKER_CONCURRENCY", 2),
		SystemAdminEmails: parseEmailList(os.Getenv("PINE_SYSTEM_ADMIN_EMAILS")),

		PublicBaseURL: strings.TrimRight(envOr("PINE_PUBLIC_BASE_URL", "http://localhost:8080"), "/"),
		SMTPHost:      strings.TrimSpace(os.Getenv("PINE_SMTP_HOST")),
		SMTPPort:      envIntOr("PINE_SMTP_PORT", 587),
		SMTPUsername:  strings.TrimSpace(os.Getenv("PINE_SMTP_USERNAME")),
		SMTPPassword:  os.Getenv("PINE_SMTP_PASSWORD"),
		SMTPFrom:      envOr("PINE_SMTP_FROM", "Pine AI 研发平台 <no-reply@pine.local>"),
	}

	if cfg.DatabaseURL == "" {
		return Config{}, fmt.Errorf("未设置 PINE_DATABASE_URL，请配置 PostgreSQL 连接字符串")
	}

	// 主密钥必须由部署方显式提供：禁止静默生成进程内随机密钥，否则重启后已加密的密钥库全部无法解密。
	if cfg.MasterKeyHex == "" {
		return Config{}, fmt.Errorf("未设置 PINE_MASTER_KEY，请提供 64 位十六进制（32 字节）主密钥")
	}

	if _, err := hex.DecodeString(cfg.MasterKeyHex); err != nil || len(cfg.MasterKeyHex) != 64 {
		return Config{}, fmt.Errorf("PINE_MASTER_KEY 必须是 64 位十六进制字符串（32 字节）")
	}

	switch cfg.Environment {
	case "production", "development":
	default:
		return Config{}, fmt.Errorf("不支持的 PINE_ENV: %s（可选 production / development）", cfg.Environment)
	}

	switch cfg.Mode {
	case "all", "api", "worker", "proxy":
	default:
		return Config{}, fmt.Errorf("不支持的 PINE_MODE: %s", cfg.Mode)
	}

	switch cfg.SandboxDriver {
	case "docker", "cloud":
	default:
		return Config{}, fmt.Errorf("不支持的 PINE_SANDBOX_DRIVER: %s（可选 docker / cloud）", cfg.SandboxDriver)
	}
	if cfg.SandboxDriver == "cloud" && strings.TrimSpace(os.Getenv("PINE_CLOUD_SANDBOX_URL")) == "" {
		return Config{}, fmt.Errorf("启用 cloud 沙箱驱动时必须设置 PINE_CLOUD_SANDBOX_URL")
	}

	// 持久化数据目录必须可创建且可写：启动前校验失败直接终止，避免运行期业务数据无落盘位置。
	if err := storage.Ensure(ctx); err != nil {
		return Config{}, fmt.Errorf("初始化持久化数据目录（PINE_DATA_DIR）失败: %w", err)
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
