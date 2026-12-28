# Matrix 项目编程沙箱极薄派生镜像（参数化支持全部 Debian/Ubuntu 官方语言基础镜像）
# 构建示例：
#   docker build -f deploy/sandbox/Dockerfile --build-arg BASE_IMAGE=node:22-bookworm-slim -t matrix-sbx/node:22 .
#   docker build -f deploy/sandbox/Dockerfile --build-arg BASE_IMAGE=golang:1.27-bookworm -t matrix-sbx/go:1.27 .
#   docker build -f deploy/sandbox/Dockerfile --build-arg BASE_IMAGE=python:3.12-slim -t matrix-sbx/python:3.12 .
#   docker build -f deploy/sandbox/Dockerfile --build-arg BASE_IMAGE=maven:3.9-eclipse-temurin-17 -t matrix-sbx/maven:17 .
ARG BASE_IMAGE=node:22-bookworm-slim
FROM ${BASE_IMAGE}

# 默认使用国内阿里云镜像加速首次构建；设为 official 或空字符串可直接使用官方源。
ARG APT_MIRROR=mirrors.aliyun.com
ENV DEBIAN_FRONTEND=noninteractive

# 在官方语言基础镜像上统一叠一层轻量编程 CLI 工具链（增量约 30-60MB）：
# - 检索与文本：ripgrep (rg)、fd-find (fd)、jq、diffutils
# - 网络与进程诊断：curl、procps (ps/pkill)、iproute2 (ss)、netcat-openbsd (nc)、lsof
# - 仓同步与归档：git、ca-certificates、unzip、zip、python3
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
