package engine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"pine/internal/sandbox"
)

// SplitAuthHeader 将 "Header-Name: value" 或纯认证令牌拆分为规范的 HTTP 请求头名与值。
func SplitAuthHeader(raw string) (name, val string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", ""
	}
	if k, v, ok := strings.Cut(trimmed, ":"); ok {
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k != "" && v != "" && !strings.ContainsAny(k, " \t\r\n") {
			return k, v
		}
	}
	return "Authorization", trimmed
}

// SanitizeMCPServerKey 将展示名规范化为 TOML/JSON 安全的唯一服务器键名。
func SanitizeMCPServerKey(name string, idx int, used map[string]bool) string {
	var sb strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			sb.WriteRune(r)
		} else if sb.Len() > 0 {
			last := sb.String()[sb.Len()-1]
			if last != '_' {
				sb.WriteByte('_')
			}
		}
	}
	key := strings.Trim(sb.String(), "_-")
	if key == "" {
		key = fmt.Sprintf("mcp_%d", idx+1)
	}
	base := key
	for n := 2; used[key]; n++ {
		key = fmt.Sprintf("%s_%d", base, n)
	}
	used[key] = true
	return key
}

// NormalizedMCPTransport 返回规范化后的 MCP 传输协议（streamable_http | sse | stdio）。
func NormalizedMCPTransport(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "sse":
		return "sse"
	case "stdio":
		return "stdio"
	default:
		return "streamable_http"
	}
}

// BuildJSONMCPConfig 构造各外部引擎通用的 JSON MCP 配置文档（{"mcpServers": {...}}），
// 并按引擎方言输出对应字段，同时返回需要注入进程环境的敏感头环境变量映射。
// dialect 支持："antigravity" | "codebuddy" | "cursor"。
func BuildJSONMCPConfig(servers []MCPServerConfig, dialect string) ([]byte, map[string]string, error) {
	mcpMap := make(map[string]any, len(servers))
	extraEnv := make(map[string]string)
	used := make(map[string]bool, len(servers))

	for i, srv := range servers {
		key := SanitizeMCPServerKey(srv.Name, i, used)
		tr := NormalizedMCPTransport(srv.Transport)

		switch tr {
		case "stdio":
			cmd := strings.TrimSpace(srv.Command)
			if cmd == "" {
				continue
			}
			entry := map[string]any{
				"command": cmd,
				"args":    srv.Args,
			}
			if dialect == "codebuddy" || dialect == "cursor" {
				entry["type"] = "stdio"
			}
			if len(srv.Env) > 0 {
				envCopy := make(map[string]string, len(srv.Env))
				maps.Copy(envCopy, srv.Env)
				entry["env"] = envCopy
			}
			mcpMap[key] = entry

		default:
			endpoint := strings.TrimSpace(srv.EndpointURL)
			if endpoint == "" {
				continue
			}
			entry := map[string]any{}
			switch dialect {
			case "antigravity":
				entry["serverUrl"] = endpoint
				entry["url"] = endpoint
			case "codebuddy":
				if tr == "sse" {
					entry["type"] = "sse"
				} else {
					entry["type"] = "http"
				}
				entry["url"] = endpoint
			default: // cursor
				entry["url"] = endpoint
			}
			if srv.AuthHeaderName != "" && srv.AuthHeaderVal != "" {
				if dialect == "cursor" {
					envVar := fmt.Sprintf("PINE_MCP_HDR_%d", i+1)
					extraEnv[envVar] = srv.AuthHeaderVal
					entry["headers"] = map[string]string{
						srv.AuthHeaderName: "${env:" + envVar + "}",
					}
				} else {
					entry["headers"] = map[string]string{
						srv.AuthHeaderName: srv.AuthHeaderVal,
					}
				}
			}
			mcpMap[key] = entry
		}
	}

	doc := map[string]any{"mcpServers": mcpMap}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	return append(b, '\n'), extraEnv, nil
}

// BuildCodexMCPTOML 生成 OpenAI Codex `config.toml` 的 `[mcp_servers.<key>]` 段落，
// 并将 Bearer 认证令牌通过环境变量注入避免明文落盘。
func BuildCodexMCPTOML(servers []MCPServerConfig) (string, map[string]string) {
	if len(servers) == 0 {
		return "", nil
	}
	var sb strings.Builder
	extraEnv := make(map[string]string)
	used := make(map[string]bool, len(servers))

	tomlStr := func(s string) string {
		b, _ := json.Marshal(s)
		return string(b)
	}

	for i, srv := range servers {
		key := SanitizeMCPServerKey(srv.Name, i, used)
		tr := NormalizedMCPTransport(srv.Transport)

		switch tr {
		case "stdio":
			cmd := strings.TrimSpace(srv.Command)
			if cmd == "" {
				continue
			}
			fmt.Fprintf(&sb, "\n[mcp_servers.%s]\n", key)
			fmt.Fprintf(&sb, "command = %s\n", tomlStr(cmd))
			if len(srv.Args) > 0 {
				quoted := make([]string, len(srv.Args))
				for idx, a := range srv.Args {
					quoted[idx] = tomlStr(a)
				}
				fmt.Fprintf(&sb, "args = [%s]\n", strings.Join(quoted, ", "))
			}
			if len(srv.Env) > 0 {
				keys := slices.Sorted(maps.Keys(srv.Env))
				pairs := make([]string, 0, len(keys))
				for _, k := range keys {
					pairs = append(pairs, fmt.Sprintf("%s = %s", tomlStr(k), tomlStr(srv.Env[k])))
				}
				fmt.Fprintf(&sb, "env = { %s }\n", strings.Join(pairs, ", "))
			}
		default:
			endpoint := strings.TrimSpace(srv.EndpointURL)
			if endpoint == "" {
				continue
			}
			fmt.Fprintf(&sb, "\n[mcp_servers.%s]\n", key)
			fmt.Fprintf(&sb, "url = %s\n", tomlStr(endpoint))
			if srv.AuthHeaderName != "" && srv.AuthHeaderVal != "" {
				envVar := fmt.Sprintf("PINE_MCP_HDR_%d", i+1)
				if strings.EqualFold(srv.AuthHeaderName, "Authorization") {
					if tok, ok := strings.CutPrefix(srv.AuthHeaderVal, "Bearer "); ok && strings.TrimSpace(tok) != "" {
						extraEnv[envVar] = strings.TrimSpace(tok)
						fmt.Fprintf(&sb, "bearer_token_env_var = %s\n", tomlStr(envVar))
						continue
					}
					if tok, ok := strings.CutPrefix(srv.AuthHeaderVal, "bearer "); ok && strings.TrimSpace(tok) != "" {
						extraEnv[envVar] = strings.TrimSpace(tok)
						fmt.Fprintf(&sb, "bearer_token_env_var = %s\n", tomlStr(envVar))
						continue
					}
				}
				fmt.Fprintf(&sb, "http_headers = { %s = %s }\n", tomlStr(srv.AuthHeaderName), tomlStr(srv.AuthHeaderVal))
			}
		}
	}
	return sb.String(), extraEnv
}

// WriteSandboxFile 以原子写入与 0600 权限将内容写入隔离沙箱指定路径（可选文件锁保护）。
func WriteSandboxFile(ctx context.Context, env *ExecEnv, targetPath string, content []byte, lockFile string) error {
	dir := path.Dir(targetPath)
	b64 := base64.StdEncoding.EncodeToString(content)
	dst := ShellQuote(targetPath)
	tmp := ShellQuote(targetPath + ".tmp.$$")
	body := fmt.Sprintf(`mkdir -p %s && printf '%%s' "$PINE_FILE_B64" | base64 -d > %s && chmod 600 %s && mv -f %s %s`,
		ShellQuote(dir), tmp, tmp, tmp, dst)
	if lockFile != "" {
		body = WrapFileLock(lockFile, body)
	}
	res, err := env.Sandbox.Exec(ctx, env.SandboxID, sandbox.ExecCmd{
		Command: body,
		Env:     map[string]string{"PINE_FILE_B64": b64},
		Timeout: 15 * time.Second,
	}, nil)
	if err != nil || (res != nil && res.ExitCode != 0) {
		return fmt.Errorf("写入配置文件 %s 失败: %v", targetPath, FirstErr(err, res))
	}
	return nil
}
