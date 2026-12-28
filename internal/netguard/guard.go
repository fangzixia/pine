// Package netguard 为平台出站请求提供 SSRF 防护：禁止访问回环、内网、链路本地（云元数据）与非公网地址，
// 仅在显式开发模式或设置 MATRIX_ALLOW_PRIVATE_OUTBOUND=1 时放行私网/回环目标（用于本地联调与测试）。
package netguard

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"
)

var production atomic.Bool

// SetProduction 由进程启动入口根据配置调用：生产环境下默认阻断私网/回环出站目标。
func SetProduction(isProd bool) {
	production.Store(isProd)
}

// AllowPrivate 返回当前是否允许访问私网/回环地址。
func AllowPrivate() bool {
	if strings.TrimSpace(os.Getenv("MATRIX_ALLOW_PRIVATE_OUTBOUND")) == "1" {
		return true
	}
	return !production.Load()
}

// ValidateURL 校验出站 URL 的基本格式，并解析其目标地址是否命中受限网段。
func ValidateURL(ctx context.Context, raw string, allowPrivate bool) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fmt.Errorf("出站地址不能为空")
	}
	lower := strings.ToLower(trimmed)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return fmt.Errorf("仅支持 http/https 协议")
	}
	host := ""
	if _, after, ok := strings.Cut(trimmed, "://"); ok {
		rest := after
		if slash := strings.Index(rest, "/"); slash >= 0 {
			rest = rest[:slash]
		}
		if at := strings.LastIndex(rest, "@"); at >= 0 {
			return fmt.Errorf("出站地址不允许携带用户信息")
		}
		if colon := strings.LastIndex(rest, ":"); colon >= 0 && !strings.Contains(rest, "]") {
			host = rest[:colon]
		} else {
			host = rest
		}
	}
	host = strings.Trim(host, "[]")
	if host == "" {
		return fmt.Errorf("出站地址缺少主机名")
	}
	ip := net.ParseIP(host)
	if ip != nil {
		if IsBlockedIP(ip, allowPrivate) {
			return fmt.Errorf("目标地址 %s 属于受限网络（回环/内网/链路本地/元数据地址），已拒绝出站访问", host)
		}
		return nil
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupIPAddr(lookupCtx, host)
	if err != nil || len(addrs) == 0 {
		return fmt.Errorf("无法解析目标主机 %s: %v", host, err)
	}
	for _, addr := range addrs {
		if IsBlockedIP(addr.IP, allowPrivate) {
			return fmt.Errorf("目标主机 %s 解析到受限地址 %s（回环/内网/链路本地/元数据地址），已拒绝出站访问", host, addr.IP.String())
		}
	}
	return nil
}

// IsBlockedIP 判断目标 IP 是否属于禁止出站访问的网段。
func IsBlockedIP(ip net.IP, allowPrivate bool) bool {
	if ip == nil {
		return true
	}
	if ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() {
		return true
	}
	if isCGNAT(ip) {
		return true
	}
	if !allowPrivate {
		if ip.IsLoopback() || ip.IsPrivate() {
			return true
		}
	}
	return false
}

func isCGNAT(ip net.IP) bool {
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	// 100.64.0.0/10 运营商级 NAT 共享地址段，常用于云上内网与容器网络。
	return v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127
}

// NewTransport 返回带目标地址校验的 HTTP Transport：每次拨号前解析并校验 IP，阻止 DNS 重绑定与私网访问。
func NewTransport(allowPrivate bool) *http.Transport {
	base, ok := http.DefaultTransport.(*http.Transport)
	var tr *http.Transport
	if ok {
		tr = base.Clone()
	} else {
		tr = &http.Transport{}
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	tr.TLSHandshakeTimeout = 25 * time.Second
	tr.ResponseHeaderTimeout = 90 * time.Second
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if ip := net.ParseIP(host); ip != nil {
			if IsBlockedIP(ip, allowPrivate) {
				return nil, fmt.Errorf("目标地址 %s 属于受限网络（回环/内网/链路本地/元数据地址），已拒绝出站访问", host)
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		}
		addrs, rerr := net.DefaultResolver.LookupIPAddr(ctx, host)
		if rerr != nil || len(addrs) == 0 {
			return nil, fmt.Errorf("无法解析目标主机 %s: %v", host, rerr)
		}
		// 优先尝试 IPv4，避免容器环境缺少 IPv6 出口时串行拨号 AAAA 耗尽超时。
		var ordered []net.IP
		for _, a := range addrs {
			if !IsBlockedIP(a.IP, allowPrivate) && a.IP.To4() != nil {
				ordered = append(ordered, a.IP)
			}
		}
		for _, a := range addrs {
			if !IsBlockedIP(a.IP, allowPrivate) && a.IP.To4() == nil {
				ordered = append(ordered, a.IP)
			}
		}
		var lastErr error
		for _, targetIP := range ordered {
			if conn, derr := dialer.DialContext(ctx, network, net.JoinHostPort(targetIP.String(), port)); derr == nil {
				return conn, nil
			} else {
				lastErr = derr
			}
		}
		if lastErr != nil {
			return nil, fmt.Errorf("连接目标主机 %s 失败: %w", host, lastErr)
		}
		return nil, fmt.Errorf("目标主机 %s 解析结果均属于受限网络或不可达，已拒绝出站访问", host)
	}
	return tr
}

// NewClient 返回带出站防护的 HTTP 客户端（自动读取当前环境是否允许私网访问）。
func NewClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: NewTransport(AllowPrivate())}
}
