package harness

import (
	"context"
	"sync"
)

type activeSessionCtrl struct {
	cancel context.CancelFunc
	steers []string
}

// ControlHub 管理运行中 Agent Session 的实时控制通道（停止与运行中纠偏指令注入）。
// 采用实例注入而非包级全局变量，保证并发安全与可测试性。
type ControlHub struct {
	mu       sync.Mutex
	sessions map[string]*activeSessionCtrl
}

// NewControlHub 创建运行中会话控制中心。
func NewControlHub() *ControlHub {
	return &ControlHub{
		sessions: make(map[string]*activeSessionCtrl),
	}
}

// Register 注册一个正在运行的会话，返回可取消的子 Context 与清理函数。
func (h *ControlHub) Register(parent context.Context, sessionID string) (context.Context, func()) {
	ctx, cancel := context.WithCancel(parent)
	if sessionID == "" {
		return ctx, cancel
	}
	h.mu.Lock()
	h.sessions[sessionID] = &activeSessionCtrl{cancel: cancel}
	h.mu.Unlock()
	cleanup := func() {
		cancel()
		h.mu.Lock()
		delete(h.sessions, sessionID)
		h.mu.Unlock()
	}
	return ctx, cleanup
}

// Steer 向运行中的会话队列注入一条实时纠偏指令；若会话当前未运行则返回 false。
func (h *ControlHub) Steer(sessionID, instruction string) bool {
	if sessionID == "" || instruction == "" {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	ctrl, ok := h.sessions[sessionID]
	if !ok {
		return false
	}
	ctrl.steers = append(ctrl.steers, instruction)
	return true
}

// DrainSteers 原子取出并清空某会话的所有待处理纠偏指令。
func (h *ControlHub) DrainSteers(sessionID string) []string {
	if sessionID == "" {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	ctrl, ok := h.sessions[sessionID]
	if !ok || len(ctrl.steers) == 0 {
		return nil
	}
	out := append([]string(nil), ctrl.steers...)
	ctrl.steers = nil
	return out
}

// Stop 向运行中的会话发送停止信号；若会话当前未运行则返回 false。
func (h *ControlHub) Stop(sessionID string) bool {
	if sessionID == "" {
		return false
	}
	h.mu.Lock()
	ctrl, ok := h.sessions[sessionID]
	h.mu.Unlock()
	if !ok {
		return false
	}
	ctrl.cancel()
	return true
}

// IsRunning 查询指定会话是否正在执行中。
func (h *ControlHub) IsRunning(sessionID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, ok := h.sessions[sessionID]
	return ok
}
