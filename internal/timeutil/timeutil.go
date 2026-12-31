// Package timeutil 统一控制面与工作节点的时间基准（默认本地时区 Asia/Shanghai，即 UTC+8）。
// 所有自然日边界切分、统计聚合、数据库会话时区与面向用户的格式化输出均以此为准，避免跨零点产生 8 小时偏差。
package timeutil

import (
	"os"
	"strings"
	"time"
)

const (
	// DefaultTimezone 是平台默认使用的本地 IANA 时区名称（东八区 UTC+8）。
	DefaultTimezone = "Asia/Shanghai"
	// DefaultOffsetSeconds 是默认本地时区相对 UTC 的固定偏移秒数（+08:00）。
	DefaultOffsetSeconds = 8 * 3600
)

// TimezoneName 返回当前生效的基准 IANA 时区名称（优先读取合法的 TZ 环境变量，默认 Asia/Shanghai）。
func TimezoneName() string {
	tz := strings.TrimSpace(os.Getenv("TZ"))
	if tz == "" {
		return DefaultTimezone
	}
	if _, err := time.LoadLocation(tz); err == nil {
		return tz
	}
	return DefaultTimezone
}

// Location 返回当前生效的本地时区对象（默认 Asia/Shanghai；若运行环境缺失系统 tzdata 则回退为固定 UTC+8）。
func Location() *time.Location {
	name := TimezoneName()
	if loc, err := time.LoadLocation(name); err == nil {
		return loc
	}
	return time.FixedZone(DefaultTimezone, DefaultOffsetSeconds)
}

// Now 返回当前时刻在平台基准时区（默认 UTC+8）下的时间值。
func Now() time.Time {
	return time.Now().In(Location())
}

// InLocal 将任意时间值转换到平台基准时区（零值原样返回）。
func InLocal(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return t.In(Location())
}

// StartOfDay 返回给定时刻在平台基准时区下对应的自然日零点（00:00:00）。
func StartOfDay(t time.Time) time.Time {
	loc := Location()
	local := t.In(loc)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
}
