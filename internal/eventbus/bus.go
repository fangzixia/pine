// Package eventbus 提供控制面与后台 Worker 之间的实时领域事件发布/订阅总线。
// 发布端只需发出客观事实事件，订阅端按租户与作用域独立消费，实现推送与订阅完全解耦。
package eventbus

import (
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"pine/internal/domain"
)

// EventType 定义事件总线支持的实时领域事件类型。
type EventType string

const (
	// EventJobLog 表示任务新增了一条日志记录（同步携带清洗后的可读动态摘要）。
	EventJobLog EventType = "job.log"
	// EventJobState 表示异步任务状态或进度发生变化。
	EventJobState EventType = "job.state"
	// EventRequirementState 表示需求状态或迭代轮次发生变化。
	EventRequirementState EventType = "requirement.state"
	// EventNotificationCreate 表示组织新增了一条站内通知。
	EventNotificationCreate EventType = "notification.created"
)

// JobStatePayload 描述任务状态变更事件的轻量载荷。
type JobStatePayload struct {
	ID            string `json:"id"`
	ProjectID     string `json:"project_id,omitempty"`
	RequirementID string `json:"requirement_id,omitempty"`
	Kind          string `json:"kind"`
	Title         string `json:"title,omitempty"`
	Status        string `json:"status"`
	Progress      int    `json:"progress"`
	LastError     string `json:"last_error,omitempty"`
}

// RequirementStatePayload 描述需求状态流转事件的轻量载荷。
type RequirementStatePayload struct {
	ID           string                   `json:"id"`
	ProjectID    string                   `json:"project_id"`
	Status       domain.RequirementStatus `json:"status"`
	CurrentRound int                      `json:"current_round"`
	UpdatedAt    time.Time                `json:"updated_at"`
}

// Event 表示在事件总线上流转的统一领域事件信封（严格按 OrganizationID 做租户隔离）。
type Event struct {
	Type           EventType                `json:"type"`
	OrganizationID string                   `json:"organization_id"`
	ProjectID      string                   `json:"project_id,omitempty"`
	RequirementID  string                   `json:"requirement_id,omitempty"`
	JobID          string                   `json:"job_id,omitempty"`
	TS             time.Time                `json:"ts"`
	Log            *domain.JobLog           `json:"log,omitempty"`
	Activity       *domain.LiveActivity     `json:"activity,omitempty"`
	Job            *JobStatePayload         `json:"job,omitempty"`
	Requirement    *RequirementStatePayload `json:"requirement,omitempty"`
	Notification   *domain.Notification     `json:"notification,omitempty"`
}

// Filter 定义订阅者关注的作用域与事件类型过滤条件。
type Filter struct {
	UserID    string
	ProjectID string
	JobID     string
	Types     []EventType
}

// Publisher 定义发布端依赖的最小接口，隔离具体传输实现。
type Publisher interface {
	Publish(ev Event)
}

type subscriber struct {
	id        uint64
	filter    Filter
	ch        chan Event
	closeOnce sync.Once
	closed    bool
}

func (s *subscriber) closeChan() {
	s.closeOnce.Do(func() {
		s.closed = true
		close(s.ch)
	})
}

// Bus 实现按租户分片、并发安全、非阻塞投递的进程内发布/订阅事件总线。
// 慢消费者不会阻塞发布端（Worker/Store）；需要严格保序的全量日志通道在建连时先补拉数据库历史再切实时流。
type Bus struct {
	mu     sync.RWMutex
	nextID atomic.Uint64
	orgs   map[string]map[uint64]*subscriber
}

// New 创建一个新的实时事件总线实例。
func New() *Bus {
	return &Bus{
		orgs: make(map[string]map[uint64]*subscriber),
	}
}

const defaultSubscriberBuffer = 256

// Subscribe 按组织 ID 与过滤条件注册实时订阅，返回事件通道与幂等取消函数。
func (b *Bus) Subscribe(orgID string, filter Filter) (<-chan Event, func()) {
	if b == nil || orgID == "" {
		ch := make(chan Event)
		close(ch)
		return ch, func() {}
	}
	id := b.nextID.Add(1)
	sub := &subscriber{
		id:     id,
		filter: filter,
		ch:     make(chan Event, defaultSubscriberBuffer),
	}

	b.mu.Lock()
	orgSubs := b.orgs[orgID]
	if orgSubs == nil {
		orgSubs = make(map[uint64]*subscriber)
		b.orgs[orgID] = orgSubs
	}
	orgSubs[id] = sub
	b.mu.Unlock()

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			b.mu.Lock()
			if subs := b.orgs[orgID]; subs != nil {
				delete(subs, id)
				if len(subs) == 0 {
					delete(b.orgs, orgID)
				}
			}
			b.mu.Unlock()
		})
	}
	return sub.ch, unsubscribe
}

// Publish 将领域事件非阻塞地广播给同组织下所有匹配的订阅者。
func (b *Bus) Publish(ev Event) {
	if b == nil || ev.OrganizationID == "" {
		return
	}
	if ev.TS.IsZero() {
		ev.TS = time.Now()
	}

	b.mu.RLock()
	orgSubs := b.orgs[ev.OrganizationID]
	if len(orgSubs) == 0 {
		b.mu.RUnlock()
		return
	}
	targets := make([]*subscriber, 0, len(orgSubs))
	for _, sub := range orgSubs {
		if !sub.closed && matchesFilter(ev, sub.filter) {
			targets = append(targets, sub)
		}
	}
	for _, sub := range targets {
		select {
		case sub.ch <- ev:
		default:
			// 慢消费者保护：绝不反压阻塞 Worker 或数据库写入链路。
		}
	}
	b.mu.RUnlock()
}

// CloseOrg 立即关闭指定组织的全部活跃订阅通道（用于组织停用或删除时立刻切断已建连的 SSE 流）。
func (b *Bus) CloseOrg(orgID string) {
	if b == nil || orgID == "" {
		return
	}
	b.mu.Lock()
	orgSubs := b.orgs[orgID]
	delete(b.orgs, orgID)
	for _, sub := range orgSubs {
		sub.closeChan()
	}
	b.mu.Unlock()
}

// CloseOrgUser 立即关闭指定组织内特定用户的活跃订阅通道（用于移除成员或降级后即时断开 SSE 流）。
func (b *Bus) CloseOrgUser(orgID, userID string) {
	if b == nil || orgID == "" || userID == "" {
		return
	}
	b.mu.Lock()
	orgSubs := b.orgs[orgID]
	for id, sub := range orgSubs {
		if sub.filter.UserID == userID {
			delete(orgSubs, id)
			sub.closeChan()
		}
	}
	if len(orgSubs) == 0 {
		delete(b.orgs, orgID)
	}
	b.mu.Unlock()
}

func matchesFilter(ev Event, f Filter) bool {
	if len(f.Types) > 0 && !slices.Contains(f.Types, ev.Type) {
		return false
	}
	if f.JobID != "" && ev.JobID != f.JobID {
		return false
	}
	if f.ProjectID != "" && ev.ProjectID != "" && ev.ProjectID != f.ProjectID {
		return false
	}
	// 当订阅限定了具体项目时，不带项目归属的事件（例如全局通知）除非调用方显式需要，否则不跨项目投递。
	if f.ProjectID != "" && ev.ProjectID == "" {
		return false
	}
	return true
}
