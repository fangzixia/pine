package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/client"
)

// managedSandboxBaseImages 定义平台内置薄派生沙箱镜像到官方上游基础镜像的映射。
// 首次使用时若本地尚未构建，由官方 Docker Engine SDK 自动构建并常驻本地镜像缓存，后续秒级复用。
var managedSandboxBaseImages = map[string]string{
	"matrix-sbx/node:22":     "node:22-bookworm-slim",
	"matrix-sbx/go:1.27":     "golang:1.27-bookworm",
	"matrix-sbx/python:3.12": "python:3.12-slim",
	"matrix-sbx/maven:8":     "maven:3.9-eclipse-temurin-8",
	"matrix-sbx/maven:11":    "maven:3.9-eclipse-temurin-11",
	"matrix-sbx/maven:17":    "maven:3.9-eclipse-temurin-17",
	"matrix-sbx/maven:21":    "maven:3.9-eclipse-temurin-21",
	"matrix-sbx/gradle:8":    "gradle:8-jdk17",
	"matrix-sbx/rust:1.85":   "rust:1.85-bookworm",
	"matrix-sbx/base":        "debian:bookworm-slim",
}

const fallbackSandboxDockerfile = `ARG BASE_IMAGE=node:22-bookworm-slim
FROM ${BASE_IMAGE}
ARG APT_MIRROR=mirrors.aliyun.com
ENV DEBIAN_FRONTEND=noninteractive
RUN set -eu; \
    PKGS="git ca-certificates curl jq ripgrep fd-find python3 procps iproute2 netcat-openbsd lsof unzip zip diffutils"; \
    APT_OPTS="-o Acquire::Retries=2 -o Acquire::http::Timeout=15 -o Acquire::https::Timeout=15"; \
    install_pkgs() { \
        echo "[matrix-sbx] 正在更新软件源索引..."; \
        apt-get $APT_OPTS update -qq; \
        echo "[matrix-sbx] 正在安装编程工具链（git/curl/jq/ripgrep/fd/python3 等）..."; \
        apt-get $APT_OPTS install -y -qq --no-install-recommends $PKGS; \
    }; \
    backup_dir="/tmp/matrix-apt-backup"; \
    mkdir -p "$backup_dir"; \
    if [ -f /etc/apt/sources.list ]; then cp -a /etc/apt/sources.list "$backup_dir/sources.list"; fi; \
    if [ -d /etc/apt/sources.list.d ]; then cp -a /etc/apt/sources.list.d "$backup_dir/sources.list.d"; fi; \
    used_mirror=0; \
    if [ -n "${APT_MIRROR:-}" ] && [ "${APT_MIRROR}" != "official" ]; then \
        echo "[matrix-sbx] 已启用加速软件源（${APT_MIRROR}）"; \
        for f in /etc/apt/sources.list /etc/apt/sources.list.d/*.sources /etc/apt/sources.list.d/*.list; do \
            if [ -f "$f" ]; then \
                sed -i -E "s#https?://(deb\.debian\.org|security\.debian\.org|archive\.ubuntu\.com|security\.ubuntu\.com)#http://${APT_MIRROR}#g" "$f"; \
            fi; \
        done; \
        used_mirror=1; \
    fi; \
    if ! install_pkgs; then \
        if [ "$used_mirror" = "1" ]; then \
            echo "[matrix-sbx] 加速软件源不可用，正在自动回退官方软件源重试..."; \
            if [ -f "$backup_dir/sources.list" ]; then cp -a "$backup_dir/sources.list" /etc/apt/sources.list; fi; \
            if [ -d "$backup_dir/sources.list.d" ]; then \
                rm -rf /etc/apt/sources.list.d; \
                cp -a "$backup_dir/sources.list.d" /etc/apt/sources.list.d; \
            fi; \
            install_pkgs; \
        else \
            exit 1; \
        fi; \
    fi; \
    rm -rf "$backup_dir" /var/lib/apt/lists/*; \
    if [ -x /usr/bin/fdfind ] && [ ! -e /usr/local/bin/fd ]; then ln -s /usr/bin/fdfind /usr/local/bin/fd; fi; \
    if command -v corepack >/dev/null 2>&1; then corepack enable || true; fi; \
    echo "[matrix-sbx] 编程工具链安装完成"
WORKDIR /workspace
`

// loadSandboxDockerfile 优先读取仓库或容器内的 deploy/sandbox/Dockerfile，确保单一来源；不可读时回退内置定义。
func loadSandboxDockerfile() []byte {
	for _, p := range []string{"/app/deploy/sandbox/Dockerfile", filepath.Join("deploy", "sandbox", "Dockerfile")} {
		if raw, err := os.ReadFile(p); err == nil && len(bytes.TrimSpace(raw)) > 0 {
			return raw
		}
	}
	return []byte(fallbackSandboxDockerfile)
}

// buildManagedSandboxImage 使用官方 Docker Engine SDK 基于 deploy/sandbox/Dockerfile 一次性构建薄派生沙箱镜像。
// 按目标镜像标签串行加锁，避免并发创建同栈沙箱时重复触发构建，并将关键进度实时回传调用方。
func (d *Driver) buildManagedSandboxImage(ctx context.Context, cli *client.Client, targetTag, baseImage string, onProgress func(kind, text string)) error {
	if _, err := cli.ImageInspect(ctx, targetTag); err == nil {
		return nil
	}

	lock := d.imageBuildLock(targetTag)
	if !lock.TryLock() {
		emitProgress(onProgress, "info", fmt.Sprintf("已有同技术栈任务正在构建沙箱镜像 %s，正在等待其完成并复用缓存...", targetTag))
		lock.Lock()
	}
	defer lock.Unlock()

	if _, err := cli.ImageInspect(ctx, targetTag); err == nil {
		emitProgress(onProgress, "ok", fmt.Sprintf("✓ 沙箱镜像 %s 已就绪，直接复用本地缓存", targetTag))
		return nil
	}

	// 先确保上游基础镜像已在本地就绪，再叠一层轻量编程 CLI 工具链。
	if err := d.pullImage(ctx, cli, baseImage, onProgress); err != nil {
		return err
	}

	emitProgress(onProgress, "info", fmt.Sprintf("首次使用沙箱镜像 %s（基于 %s），正在自动构建并缓存（仅首次需要，后续秒级复用）...", targetTag, baseImage))

	dockerfileBytes := loadSandboxDockerfile()
	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	if err := tw.WriteHeader(&tar.Header{
		Name: "Dockerfile",
		Mode: 0o644,
		Size: int64(len(dockerfileBytes)),
	}); err != nil {
		return fmt.Errorf("构造沙箱构建上下文失败: %w", err)
	}
	if _, err := tw.Write(dockerfileBytes); err != nil {
		return fmt.Errorf("写入沙箱 Dockerfile 失败: %w", err)
	}
	if err := tw.Close(); err != nil {
		return fmt.Errorf("封装沙箱构建 tar 失败: %w", err)
	}

	buildCtx, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	baseVal := baseImage
	buildArgs := map[string]*string{"BASE_IMAGE": &baseVal}
	if mirror := strings.TrimSpace(os.Getenv("MATRIX_SANDBOX_APT_MIRROR")); mirror != "" {
		m := mirror
		buildArgs["APT_MIRROR"] = &m
	}
	// 仅透传不含凭据的代理配置，支持企业内网或代理环境加速构建。
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy"} {
		if val := strings.TrimSpace(os.Getenv(key)); val != "" && !strings.Contains(val, "@") {
			v := val
			buildArgs[key] = &v
		}
	}

	started := time.Now()
	resp, err := cli.ImageBuild(buildCtx, bytes.NewReader(tarBuf.Bytes()), types.ImageBuildOptions{
		Tags:       []string{targetTag},
		Dockerfile: "Dockerfile",
		Remove:     true,
		BuildArgs:  buildArgs,
	})
	if err != nil {
		return fmt.Errorf("构建派生沙箱镜像 %s 失败: %w", targetTag, err)
	}
	defer func() { _ = resp.Body.Close() }()

	// 构建流本身可能长时间无输出（如 apt 下载大包），启动轻量心跳避免界面静默。
	doneCh := make(chan struct{})
	var stopOnce sync.Once
	stopHeartbeat := func() { stopOnce.Do(func() { close(doneCh) }) }
	var hbWG sync.WaitGroup
	defer func() {
		stopHeartbeat()
		hbWG.Wait()
	}()
	var progressMu sync.Mutex
	lastReport := started
	hbWG.Go(func() {
		ticker := time.NewTicker(8 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-doneCh:
				return
			case <-buildCtx.Done():
				return
			case <-ticker.C:
				progressMu.Lock()
				idle := time.Since(lastReport)
				if idle >= 8*time.Second {
					lastReport = time.Now()
					progressMu.Unlock()
					emitProgress(onProgress, "dim", fmt.Sprintf("正在构建沙箱镜像 %s（已耗时 %ds）...", targetTag, max(1, int(time.Since(started).Seconds()))))
				} else {
					progressMu.Unlock()
				}
			}
		}
	})

	dec := json.NewDecoder(resp.Body)
	lastBuildLine := ""
	for {
		var msg struct {
			Stream      string `json:"stream"`
			Error       string `json:"error"`
			ErrorDetail struct {
				Message string `json:"message"`
			} `json:"errorDetail"`
		}
		if err := dec.Decode(&msg); err != nil {
			if err == io.EOF {
				break
			}
			return fmt.Errorf("读取沙箱镜像 %s 构建流失败: %w", targetTag, err)
		}
		if detail := strings.TrimSpace(msg.ErrorDetail.Message); detail != "" {
			return fmt.Errorf("构建派生沙箱镜像 %s 失败: %s", targetTag, summarizeBuildError(detail, lastBuildLine))
		}
		if e := strings.TrimSpace(msg.Error); e != "" {
			return fmt.Errorf("构建派生沙箱镜像 %s 失败: %s", targetTag, summarizeBuildError(e, lastBuildLine))
		}
		if msg.Stream != "" {
			for line := range strings.SplitSeq(msg.Stream, "\n") {
				trimmed := strings.TrimSpace(line)
				if trimmed == "" {
					continue
				}
				// 仅匹配脚本真实输出行（避免误匹配 Docker 打印的 "Step X/Y : RUN ..." 整条命令文本）。
				if after, ok := strings.CutPrefix(trimmed, "[matrix-sbx]"); ok {
					note := strings.TrimSpace(after)
					if note != "" {
						progressMu.Lock()
						lastReport = time.Now()
						progressMu.Unlock()
						emitProgress(onProgress, "info", fmt.Sprintf("构建镜像 %s：%s", targetTag, note))
					}
					continue
				}
				if !strings.HasPrefix(trimmed, "Step ") && !strings.HasPrefix(trimmed, "--->") && !strings.HasPrefix(trimmed, "Removing intermediate container") {
					lastBuildLine = trimmed
				}
			}
		}
	}
	stopHeartbeat()
	hbWG.Wait()
	emitProgress(onProgress, "ok", fmt.Sprintf("✓ 派生沙箱镜像 %s 构建完成并已缓存（耗时 %ds）", targetTag, max(1, int(time.Since(started).Seconds()))))
	return nil
}

// summarizeBuildError 将 Docker 返回的冗长 "The command '/bin/sh -c ...' returned a non-zero code" 压缩为可读原因。
func summarizeBuildError(detail, lastBuildLine string) string {
	if strings.HasPrefix(detail, "The command '") {
		if idx := strings.LastIndex(detail, "' returned a non-zero code:"); idx != -1 {
			codePart := strings.TrimSpace(detail[idx+2:])
			if lastBuildLine != "" {
				return fmt.Sprintf("%s（%s）", lastBuildLine, codePart)
			}
			return codePart
		}
	}
	if len(detail) > 200 {
		return detail[:200] + "..."
	}
	return detail
}

func (d *Driver) imageBuildLock(tag string) *sync.Mutex {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.buildLocks == nil {
		d.buildLocks = make(map[string]*sync.Mutex)
	}
	m, ok := d.buildLocks[tag]
	if !ok {
		m = &sync.Mutex{}
		d.buildLocks[tag] = m
	}
	return m
}
