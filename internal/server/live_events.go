package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"pine/internal/apperr"
	"pine/internal/auth"
	"pine/internal/eventbus"
)

type liveActivityEnvelope struct {
	ProjectID     string    `json:"project_id,omitempty"`
	RequirementID string    `json:"requirement_id,omitempty"`
	JobID         string    `json:"job_id,omitempty"`
	Kind          string    `json:"kind"`
	Text          string    `json:"text"`
	TS            time.Time `json:"ts"`
}

const (
	liveSSEKeepaliveInterval = 25 * time.Second
	liveActivityThrottle     = 250 * time.Millisecond
)

// handleLiveEventsSSE 提供组织级（可选按 project_id 过滤）实时领域事件订阅流，
// 供工作台、需求看板与通知中心共用单一长连接按需消费：
//   - activity：清洗后的最新一条可读执行消息（按需求/任务做 250ms 尾节流合并，防止高频刷屏）
//   - requirement_state：需求状态与轮次变更（零延迟直推）
//   - job_state：任务状态与进度变更（零延迟直推）
//   - notification：新站内通知（零延迟直推）
func (s *Server) handleLiveEventsSSE(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, _ string) error {
	flusher, ok := w.(http.Flusher)
	if !ok {
		return apperr.BadRequest("SSE_UNSUPPORTED", "当前连接不支持流式响应")
	}

	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	types := []eventbus.EventType{
		eventbus.EventJobLog,
		eventbus.EventJobState,
		eventbus.EventRequirementState,
	}
	if projectID == "" {
		types = append(types, eventbus.EventNotificationCreate)
	}

	if s.bus == nil {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = fmt.Fprint(w, ": connected\n\n")
		flusher.Flush()
		return nil
	}

	ch, unsubscribe := s.bus.Subscribe(org.OrganizationID, eventbus.Filter{
		UserID:    org.UserID,
		ProjectID: projectID,
		Types:     types,
	})
	defer unsubscribe()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	// 立即发出连接就绪注释，确保浏览器 EventSource 立刻触发 open 事件。
	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	pending := make(map[string]liveActivityEnvelope)
	lastSent := make(map[string]time.Time)

	sendEvent := func(eventName string, payload any) {
		b, err := json.Marshal(payload)
		if err != nil {
			return
		}
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventName, b)
		flusher.Flush()
	}

	flushActivityKey := func(key string, now time.Time) {
		env, exists := pending[key]
		if !exists {
			return
		}
		delete(pending, key)
		lastSent[key] = now
		sendEvent("activity", env)
	}

	flushAllPending := func(now time.Time) {
		for key, env := range pending {
			delete(pending, key)
			lastSent[key] = now
			sendEvent("activity", env)
		}
	}

	flushTicker := time.NewTicker(liveActivityThrottle)
	defer flushTicker.Stop()
	keepalive := time.NewTicker(liveSSEKeepaliveInterval)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return nil

		case now := <-flushTicker.C:
			if len(pending) > 0 {
				flushAllPending(now)
			}

		case <-keepalive.C:
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()

		case ev, open := <-ch:
			if !open {
				return nil
			}
			now := time.Now()
			switch ev.Type {
			case eventbus.EventJobLog:
				if ev.Activity == nil {
					continue
				}
				key := ev.RequirementID
				if key == "" {
					key = "job:" + ev.JobID
				}
				env := liveActivityEnvelope{
					ProjectID:     ev.ProjectID,
					RequirementID: ev.RequirementID,
					JobID:         ev.JobID,
					Kind:          ev.Activity.Kind,
					Text:          ev.Activity.Text,
					TS:            ev.Activity.TS,
				}
				if prev, ok := lastSent[key]; !ok || now.Sub(prev) >= liveActivityThrottle {
					delete(pending, key)
					lastSent[key] = now
					sendEvent("activity", env)
				} else {
					pending[key] = env
				}

			case eventbus.EventRequirementState:
				if ev.Requirement == nil {
					continue
				}
				// 状态跃迁前先刷出该需求挂起的最新活动，保证前端视图时序一致。
				flushActivityKey(ev.Requirement.ID, now)
				sendEvent("requirement_state", ev.Requirement)

			case eventbus.EventJobState:
				if ev.Job == nil {
					continue
				}
				if ev.Job.RequirementID != "" {
					flushActivityKey(ev.Job.RequirementID, now)
				}
				flushActivityKey("job:"+ev.Job.ID, now)
				sendEvent("job_state", ev.Job)

			case eventbus.EventNotificationCreate:
				if ev.Notification == nil {
					continue
				}
				sendEvent("notification", ev.Notification)
			}
		}
	}
}

// handleJobSSE 提供单任务全量增量日志实时流（基于事件总线零轮询推送，
// 先订阅再补拉历史以消除竞态窗口，并在检测到序列号跳跃时按需回表补洞确保不丢日志）。
func (s *Server) handleJobSSE(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, _ string) error {
	flusher, ok := w.(http.Flusher)
	if !ok {
		return apperr.BadRequest("SSE_UNSUPPORTED", "当前连接不支持流式响应")
	}

	jobID := r.PathValue("id")
	var cursor int64
	if raw := r.URL.Query().Get("since"); raw != "" {
		cursor, _ = strconv.ParseInt(raw, 10, 64)
	}

	// 先建立事件订阅再查历史日志，彻底消除“查完历史到开始订阅之间”的事件竞态丢失窗口。
	var ch <-chan eventbus.Event
	unsubscribe := func() {}
	if s.bus != nil {
		ch, unsubscribe = s.bus.Subscribe(org.OrganizationID, eventbus.Filter{
			UserID: org.UserID,
			JobID:  jobID,
			Types:  []eventbus.EventType{eventbus.EventJobLog, eventbus.EventJobState},
		})
	}
	defer unsubscribe()

	job, logs, err := s.repo.GetJobWithLogs(r.Context(), org.OrganizationID, jobID, cursor)
	if err != nil {
		return err
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	sendLog := func(id int64, payload any) {
		b, merr := json.Marshal(payload)
		if merr != nil {
			return
		}
		_, _ = fmt.Fprintf(w, "id: %d\nevent: log\ndata: %s\n\n", id, b)
	}

	for _, l := range logs {
		if l.ID > cursor {
			sendLog(l.ID, l)
			cursor = l.ID
		}
	}
	flusher.Flush()

	if isTerminalJobStatus(job.Status) {
		b, _ := json.Marshal(job)
		_, _ = fmt.Fprintf(w, "event: done\ndata: %s\n\n", b)
		flusher.Flush()
		return nil
	}

	if s.bus == nil {
		return nil
	}

	keepalive := time.NewTicker(liveSSEKeepaliveInterval)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return nil

		case <-keepalive.C:
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()

		case ev, open := <-ch:
			if !open {
				return nil
			}
			switch ev.Type {
			case eventbus.EventJobLog:
				if ev.Log == nil || ev.Log.ID <= cursor {
					continue
				}
				// 若因极端高吞吐慢消费出现日志序号跳跃，按需回表补拉缺失区间，确保全量日志不丢条。
				if cursor > 0 && ev.Log.ID > cursor+1 {
					if _, missing, merr := s.repo.GetJobWithLogs(r.Context(), org.OrganizationID, jobID, cursor); merr == nil {
						for _, ml := range missing {
							if ml.ID > cursor {
								sendLog(ml.ID, ml)
								cursor = ml.ID
							}
						}
						flusher.Flush()
						continue
					}
				}
				sendLog(ev.Log.ID, ev.Log)
				cursor = ev.Log.ID
				flusher.Flush()

			case eventbus.EventJobState:
				if ev.Job == nil || !isTerminalJobStatus(ev.Job.Status) {
					continue
				}
				// 终态前做一次收尾补拉，确保结束前的最后几条日志与完整终态任务信息完整下发。
				finalJob, tailLogs, ferr := s.repo.GetJobWithLogs(r.Context(), org.OrganizationID, jobID, cursor)
				if ferr == nil {
					for _, l := range tailLogs {
						if l.ID > cursor {
							sendLog(l.ID, l)
							cursor = l.ID
						}
					}
					b, _ := json.Marshal(finalJob)
					_, _ = fmt.Fprintf(w, "event: done\ndata: %s\n\n", b)
					flusher.Flush()
				}
				return nil
			}
		}
	}
}

func isTerminalJobStatus(status string) bool {
	return status != "running" && status != "queued"
}
