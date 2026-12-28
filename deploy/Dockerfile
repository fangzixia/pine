# Stage 1: 构建 Lit 3 前端静态产物
FROM node:22-alpine AS web-builder
WORKDIR /app/web
COPY web/package*.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

# Stage 2: 编译 Go 1.27 单体服务端（内嵌 web/dist）
FROM golang:1.27-alpine AS go-builder
WORKDIR /app
# 允许通过构建参数指定 Go 模块代理（默认官方源；国内网络可传 https://goproxy.cn,direct）。
ARG GOPROXY=https://proxy.golang.org,direct
ENV GOPROXY=${GOPROXY}
COPY go.mod go.sum* ./
RUN go mod download
COPY . .
COPY --from=web-builder /app/web/dist ./web/dist
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/matrix ./cmd/matrix

# Stage 3: 最小运行时镜像（含无头 Chromium 与中文字体，支撑 chromedp 真实页面渲染与截图）
FROM alpine:3.21
RUN apk add --no-cache ca-certificates git tzdata openssh-client docker-cli chromium nss freetype harfbuzz font-noto-cjk
WORKDIR /app
COPY --from=go-builder /out/matrix /usr/local/bin/matrix
COPY deploy/sandbox/Dockerfile /app/deploy/sandbox/Dockerfile
EXPOSE 8080
ENV MATRIX_LISTEN_ADDR=:8080
ENV CHROME_BIN=/usr/bin/chromium-browser
ENTRYPOINT ["matrix"]
