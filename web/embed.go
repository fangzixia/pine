// Package web 通过 embed.FS 将 Vite 构建后的 Lit 3 前端静态产物内嵌至单一 Go 二进制中。
package web

import "embed"

//go:embed all:dist
var DistFS embed.FS
