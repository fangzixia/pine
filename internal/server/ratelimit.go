package server

import (
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

type orgRateBucket struct {
	tokens   float64
	lastTick time.Time
}

// orgRateLimiter 为多租户 API 提供按组织 ID 分桶的令牌桶限流器，防止单一租户高并发刷接口拖垮控制面。
type orgRateLimiter struct {
	mu           sync.Mutex
	buckets      map[string]*orgRateBucket
	ratePerSec   float64
	burst        float64
	lastSweep    time.Time
	sweepEvery   time.Duration
	staleTimeout time.Duration
}

func newOrgRateLimiter() *orgRateLimiter {
	rpm := 300
	if raw := strings.TrimSpace(os.Getenv("PINE_ORG_RATE_LIMIT_RPM")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			rpm = n
		}
	}
	burst := max(30, rpm/5)
	return &orgRateLimiter{
		buckets:      make(map[string]*orgRateBucket),
		ratePerSec:   float64(rpm) / 60.0,
		burst:        float64(burst),
		sweepEvery:   5 * time.Minute,
		staleTimeout: 10 * time.Minute,
	}
}

// Allow 按组织 ID 消耗指定权重令牌；超限时返回 false 与建议重试秒数。
func (l *orgRateLimiter) Allow(orgID string, cost float64) (allowed bool, retryAfterSec int) {
	if l == nil || strings.TrimSpace(orgID) == "" {
		return true, 0
	}
	if cost <= 0 {
		cost = 1
	}
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.lastSweep.IsZero() || now.Sub(l.lastSweep) > l.sweepEvery {
		for k, b := range l.buckets {
			if now.Sub(b.lastTick) > l.staleTimeout {
				delete(l.buckets, k)
			}
		}
		l.lastSweep = now
	}
	b, ok := l.buckets[orgID]
	if !ok {
		b = &orgRateBucket{tokens: l.burst, lastTick: now}
		l.buckets[orgID] = b
	} else {
		elapsed := now.Sub(b.lastTick).Seconds()
		if elapsed > 0 {
			b.tokens = min(l.burst, b.tokens+elapsed*l.ratePerSec)
			b.lastTick = now
		}
	}
	if b.tokens < cost {
		deficit := cost - b.tokens
		waitSec := int(deficit/l.ratePerSec) + 1
		return false, max(1, waitSec)
	}
	b.tokens -= cost
	return true, 0
}
