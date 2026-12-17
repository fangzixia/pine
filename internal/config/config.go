// Package config 负责从环境变量加载 Matrix 控制面与工作节点的运行配置。
package config

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Config 定义 Matrix 服务运行所需的全部配置项。
type Config struct {
	Version           string // 当前构建版本号
	Slot              string // 当前运行槽位（blue / green / local）
	Mode              string // 运行模式：all | api | worker | proxy
	ListenAddr        string // 主 HTTP 服务监听地址
	PreviewListenAddr string // 独立泛域名预览反代监听地址（可选，空则复用主端口）
	PreviewBaseDomain string // 预览泛域名基础域（如 preview.matrix.local 或 lvh.me）
	DatabaseURL       string // PostgreSQL 连接字符串（空时可使用内存开发仓储）
	MasterKeyHex      string // 32 字节 AES-256-GCM 主密钥（64 位十六进制）
	WorkspaceRoot     string // 本地沙箱与 Git 工作区根目录
	SandboxDriver     string // 沙箱驱动：docker | local
	DeployerURL       string // 独立蓝绿发布守卫地址
	DeployerToken     string // 蓝绿发布守卫内部鉴权令牌
	RunnerMode        string // 执行器模式：real | mock
	WorkerConcurrency int    // 后台队列并发度
	PlatformOpenAIKey string // 平台托管 OpenAI 兼容密钥
	PlatformGeminiKey string // 平台托管 Gemini 密钥
	PlatformClaudeKey string // 平台托管 Anthropic 密钥
	GitHubClientID    string // GitHub OAuth Client ID
	GitHubSecret      string // GitHub OAuth Client Secret
}

// Load 从环境变量读取并校验服务配置。
func Load() (Config, error) {
	cfg := Config{
		Version:           envOr("MATRIX_VERSION", "v0.1.0"),
		Slot:              envOr("MATRIX_SLOT", "blue"),
		Mode:              strings.ToLower(envOr("MATRIX_MODE", "all")),
		ListenAddr:        envOr("MATRIX_LISTEN_ADDR", ":8080"),
		PreviewListenAddr: os.Getenv("MATRIX_PREVIEW_LISTEN_ADDR"),
		PreviewBaseDomain: envOr("MATRIX_PREVIEW_BASE_DOMAIN", "lvh.me:8080"),
		DatabaseURL:       os.Getenv("MATRIX_DATABASE_URL"),
		MasterKeyHex:      os.Getenv("MATRIX_MASTER_KEY"),
		WorkspaceRoot:     envOr("MATRIX_WORKSPACE_ROOT", ".matrix-workspaces"),
		SandboxDriver:     strings.ToLower(envOr("MATRIX_SANDBOX_DRIVER", "local")),
		DeployerURL:       envOr("MATRIX_DEPLOYER_URL", "http://127.0.0.1:9090"),
		DeployerToken:     envOr("MATRIX_DEPLOYER_TOKEN", "dev-deployer-token"),
		RunnerMode:        strings.ToLower(envOr("MATRIX_RUNNER_MODE", "mock")),
		WorkerConcurrency: envIntOr("MATRIX_WORKER_CONCURRENCY", 4),
		PlatformOpenAIKey: os.Getenv("MATRIX_OPENAI_API_KEY"),
		PlatformGeminiKey: os.Getenv("MATRIX_GEMINI_API_KEY"),
		PlatformClaudeKey: os.Getenv("MATRIX_ANTHROPIC_API_KEY"),
		GitHubClientID:    os.Getenv("MATRIX_GITHUB_CLIENT_ID"),
		GitHubSecret:      os.Getenv("MATRIX_GITHUB_CLIENT_SECRET"),
	}

	if cfg.MasterKeyHex == "" {
		// 开发模式未显式提供主密钥时生成进程内随机密钥，避免硬编码弱密钥。
		var raw [32]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return Config{}, fmt.Errorf("生成临时主密钥失败: %w", err)
		}
		cfg.MasterKeyHex = hex.EncodeToString(raw[:])
	}

	if _, err := hex.DecodeString(cfg.MasterKeyHex); err != nil || len(cfg.MasterKeyHex) != 64 {
		return Config{}, fmt.Errorf("MATRIX_MASTER_KEY 必须是 64 位十六进制字符串（32 字节）")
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
