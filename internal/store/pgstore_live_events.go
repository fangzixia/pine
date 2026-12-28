package store

import (
	"context"
	"time"

	"matrix/internal/domain"
	"matrix/internal/eventbus"
)

type jobScope struct {
	OrganizationID string
	ProjectID      string
	RequirementID  string
	Kind           string
	Title          string
}

const maxCachedJobScopes = 2048

// SetEventBus 注入实时事件总线；仓储层在数据落库成功后自动发布客观事实事件，
// 与下游订阅方式（工作台、看板、详情页 SSE 等）完全隔离。
func (p *PGStore) SetEventBus(bus *eventbus.Bus) {
	p.bus = bus
}

func (p *PGStore) cacheJobScope(jobID string, sc jobScope) {
	if jobID == "" || sc.OrganizationID == "" {
		return
	}
	p.jobScopeMu.Lock()
	if p.jobScopes == nil {
		p.jobScopes = make(map[string]jobScope, 64)
	}
	if len(p.jobScopes) >= maxCachedJobScopes {
		// 超过上限时清空重建，避免常驻进程无限增长。
		clear(p.jobScopes)
	}
	p.jobScopes[jobID] = sc
	p.jobScopeMu.Unlock()
}

func (p *PGStore) resolveJobScope(ctx context.Context, jobID string) (jobScope, bool) {
	if jobID == "" {
		return jobScope{}, false
	}
	p.jobScopeMu.RLock()
	sc, ok := p.jobScopes[jobID]
	p.jobScopeMu.RUnlock()
	if ok {
		return sc, true
	}

	var fetched jobScope
	err := p.pool.QueryRow(ctx, `
		SELECT organization_id::text, COALESCE(project_id::text, ''), COALESCE(requirement_id::text, ''), kind, title
		FROM jobs WHERE id = $1::uuid
	`, jobID).Scan(&fetched.OrganizationID, &fetched.ProjectID, &fetched.RequirementID, &fetched.Kind, &fetched.Title)
	if err != nil {
		return jobScope{}, false
	}
	p.cacheJobScope(jobID, fetched)
	return fetched, true
}

func (p *PGStore) publishJobLog(ctx context.Context, lg domain.JobLog) {
	if p.bus == nil {
		return
	}
	sc, ok := p.resolveJobScope(ctx, lg.JobID)
	if !ok {
		return
	}
	logCopy := lg
	var actPtr *domain.LiveActivity
	if act, valid := domain.ExtractLiveActivity(lg.JobID, lg.Kind, lg.Text, lg.TS); valid {
		actPtr = &act
	}
	p.bus.Publish(eventbus.Event{
		Type:           eventbus.EventJobLog,
		OrganizationID: sc.OrganizationID,
		ProjectID:      sc.ProjectID,
		RequirementID:  sc.RequirementID,
		JobID:          lg.JobID,
		TS:             lg.TS,
		Log:            &logCopy,
		Activity:       actPtr,
	})
}

func (p *PGStore) publishJobState(j domain.Job) {
	if p.bus == nil || j.OrganizationID == "" {
		return
	}
	p.cacheJobScope(j.ID, jobScope{
		OrganizationID: j.OrganizationID,
		ProjectID:      j.ProjectID,
		RequirementID:  j.RequirementID,
		Kind:           j.Kind,
		Title:          j.Title,
	})
	p.bus.Publish(eventbus.Event{
		Type:           eventbus.EventJobState,
		OrganizationID: j.OrganizationID,
		ProjectID:      j.ProjectID,
		RequirementID:  j.RequirementID,
		JobID:          j.ID,
		TS:             time.Now(),
		Job: &eventbus.JobStatePayload{
			ID:            j.ID,
			ProjectID:     j.ProjectID,
			RequirementID: j.RequirementID,
			Kind:          j.Kind,
			Title:         j.Title,
			Status:        j.Status,
			Progress:      j.Progress,
			LastError:     j.LastError,
		},
	})
}

func (p *PGStore) publishRequirementState(orgID, projectID, reqID string, status domain.RequirementStatus, currentRound int, updatedAt time.Time) {
	if p.bus == nil || orgID == "" || reqID == "" {
		return
	}
	if updatedAt.IsZero() {
		updatedAt = time.Now()
	}
	p.bus.Publish(eventbus.Event{
		Type:           eventbus.EventRequirementState,
		OrganizationID: orgID,
		ProjectID:      projectID,
		RequirementID:  reqID,
		TS:             updatedAt,
		Requirement: &eventbus.RequirementStatePayload{
			ID:           reqID,
			ProjectID:    projectID,
			Status:       status,
			CurrentRound: currentRound,
			UpdatedAt:    updatedAt,
		},
	})
}

func (p *PGStore) publishNotification(n domain.Notification) {
	if p.bus == nil || n.OrganizationID == "" {
		return
	}
	notifCopy := n
	p.bus.Publish(eventbus.Event{
		Type:           eventbus.EventNotificationCreate,
		OrganizationID: n.OrganizationID,
		TS:             n.CreatedAt,
		Notification:   &notifCopy,
	})
}

func isActiveRequirementStatus(s domain.RequirementStatus) bool {
	switch s {
	case domain.StatusPlanning, domain.StatusPlanReview, domain.StatusDeveloping, domain.StatusTesting, domain.StatusDeploying:
		return true
	default:
		return false
	}
}

// attachLatestActivities 为处于运行态的需求与异步任务批量填充首屏最新一条可读执行动态，
// 与 SSE 增量流形成“首屏快照 + 增量订阅”闭环，避免刚打开页面等待下一条日志期间出现空白。
func (p *PGStore) attachLatestActivities(ctx context.Context, orgID string, reqs []domain.Requirement, jobs []domain.Job) {
	if orgID == "" || (len(reqs) == 0 && len(jobs) == 0) {
		return
	}

	activeReqIDs := make([]string, 0)
	seenReq := make(map[string]struct{})
	for i := range reqs {
		if isActiveRequirementStatus(reqs[i].Status) {
			if _, ok := seenReq[reqs[i].ID]; !ok {
				seenReq[reqs[i].ID] = struct{}{}
				activeReqIDs = append(activeReqIDs, reqs[i].ID)
			}
		}
	}

	reqToJob := make(map[string]string, len(activeReqIDs))
	jobIDSet := make(map[string]struct{})

	if len(activeReqIDs) > 0 {
		rows, err := p.pool.Query(ctx, `
			SELECT DISTINCT ON (requirement_id) requirement_id::text, id::text
			FROM jobs
			WHERE organization_id = $1::uuid
			  AND requirement_id = ANY($2::uuid[])
			ORDER BY requirement_id,
			         CASE WHEN status IN ('running', 'queued') THEN 0 ELSE 1 END,
			         created_at DESC
		`, orgID, activeReqIDs)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var reqID, jobID string
				if rows.Scan(&reqID, &jobID) == nil {
					reqToJob[reqID] = jobID
					jobIDSet[jobID] = struct{}{}
				}
			}
		}
	}

	for i := range jobs {
		if jobs[i].Status == "running" || jobs[i].Status == "queued" {
			jobIDSet[jobs[i].ID] = struct{}{}
		}
	}
	if len(jobIDSet) == 0 {
		return
	}

	jobIDs := make([]string, 0, len(jobIDSet))
	for jid := range jobIDSet {
		jobIDs = append(jobIDs, jid)
	}

	// 利用 idx_job_logs_job_id (job_id, id) 复合索引对每个活跃任务倒序扫描最近 20 条非内部日志，
	// 经统一清洗函数挑出最新一条可读执行消息。
	actByJob := make(map[string]domain.LiveActivity, len(jobIDs))
	rows, err := p.pool.Query(ctx, `
		SELECT j.id::text, l.kind, l.text, l.ts
		FROM unnest($1::uuid[]) AS j(id)
		CROSS JOIN LATERAL (
			SELECT kind, text, ts
			FROM job_logs
			WHERE job_id = j.id
			  AND kind NOT IN ('usage', 'stats', 'todo', 'compact')
			ORDER BY id DESC
			LIMIT 20
		) l
	`, jobIDs)
	if err != nil {
		return
	}
	defer rows.Close()

	for rows.Next() {
		var jobID, kind, text string
		var ts time.Time
		if rows.Scan(&jobID, &kind, &text, &ts) != nil {
			continue
		}
		if _, exists := actByJob[jobID]; exists {
			continue
		}
		if act, ok := domain.ExtractLiveActivity(jobID, kind, text, ts); ok {
			actByJob[jobID] = act
		}
	}

	for i := range reqs {
		if jid, ok := reqToJob[reqs[i].ID]; ok {
			if act, has := actByJob[jid]; has {
				actCopy := act
				reqs[i].LatestActivity = &actCopy
			}
		}
	}
	for i := range jobs {
		if act, has := actByJob[jobs[i].ID]; has {
			actCopy := act
			jobs[i].LatestActivity = &actCopy
		}
	}
}
