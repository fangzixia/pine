// Package queue 实现基于 PostgreSQL FOR UPDATE SKIP LOCKED 与租约续期/过期回收的可靠异步任务队列。
package queue

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"pine/internal/db"
)

// JobRecord 表示数据库中的一条队列任务记录。
type JobRecord struct {
	ID             string          `json:"id"`
	OrganizationID string          `json:"organization_id"`
	ProjectID      string          `json:"project_id,omitempty"`
	RequirementID  string          `json:"requirement_id,omitempty"`
	QueueName      string          `json:"queue_name"`
	Kind           string          `json:"kind"`
	Title          string          `json:"title"`
	Payload        json.RawMessage `json:"payload"`
	Status         string          `json:"status"`
	Progress       int             `json:"progress"`
	Attempts       int             `json:"attempts"`
	MaxAttempts    int             `json:"max_attempts"`
}

// PGQueue 封装 PostgreSQL 队列入队、抢占与日志追加操作。
type PGQueue struct {
	pool   *pgxpool.Pool
	logger *slog.Logger
}

// NewPGQueue 创建 PostgreSQL 任务队列实例。
func NewPGQueue(pool *pgxpool.Pool, logger *slog.Logger) *PGQueue {
	return &PGQueue{pool: pool, logger: logger}
}

// Enqueue 将新任务持久化写入 PostgreSQL 任务队列表，等待 Worker 原子抢占执行。
func (q *PGQueue) Enqueue(ctx context.Context, job JobRecord) (string, error) {
	if job.ID == "" {
		job.ID = db.NewUUIDv7()
	}
	if job.QueueName == "" {
		job.QueueName = "default"
	}
	if job.MaxAttempts <= 0 {
		job.MaxAttempts = 3
	}
	if len(job.Payload) == 0 {
		job.Payload = json.RawMessage(`{}`)
	}

	_, err := q.pool.Exec(ctx, `
		INSERT INTO jobs (id, organization_id, project_id, requirement_id, queue_name, kind, title, payload, status, max_attempts)
		VALUES ($1, $2, NULLIF($3, '')::uuid, NULLIF($4, '')::uuid, $5, $6, $7, $8, 'queued', $9)
	`, job.ID, job.OrganizationID, job.ProjectID, job.RequirementID, job.QueueName, job.Kind, job.Title, job.Payload, job.MaxAttempts)
	if err != nil {
		return "", fmt.Errorf("入队任务失败: %w", err)
	}
	return job.ID, nil
}

// ClaimNext 使用 FOR UPDATE SKIP LOCKED 原子抢占一条到期可执行任务并设置租约：
//  1. 仅领取所属组织处于 active 且未删除状态的任务，停用/删除组织自动止流；
//  2. 在 SQL 层直接按组织当前活跃任务数对比 organizations.settings.max_concurrency 跳过已满载租户，
//     彻底消除单租户在 Worker 内存等待槽位导致的全局队头阻塞（Noisy Neighbor）并天然支持多副本并发控制；
//  3. 按组织当前活跃任务数升序、创建时间升序调度，保证空载租户优先获得算力公平性；
//  4. 同时回收租约已过期的 running 任务，保证 Worker 崩溃后任务可被重新领取。
func (q *PGQueue) ClaimNext(ctx context.Context, workerID, queueName string, lease time.Duration, defaultMaxConcurrency int) (*JobRecord, error) {
	if queueName == "" {
		queueName = "default"
	}
	if defaultMaxConcurrency <= 0 {
		defaultMaxConcurrency = 2
	}
	row := q.pool.QueryRow(ctx, `
		WITH org_active_counts AS (
			SELECT organization_id, COUNT(*)::int AS running_cnt
			FROM jobs
			WHERE queue_name = $1
			  AND status = 'running'
			  AND (lease_expires_at IS NULL OR lease_expires_at >= NOW())
			GROUP BY organization_id
		),
		next_job AS (
			SELECT j.id
			FROM jobs j
			JOIN organizations o ON o.id = j.organization_id
			LEFT JOIN org_active_counts c ON c.organization_id = j.organization_id
			WHERE j.queue_name = $1
			  AND o.deleted_at IS NULL
			  AND o.status = 'active'
			  AND j.attempts < j.max_attempts
			  AND (
			      (j.status = 'queued' AND j.run_after <= NOW())
			      OR (j.status = 'running' AND j.lease_expires_at IS NOT NULL AND j.lease_expires_at < NOW())
			  )
			  AND COALESCE(c.running_cnt, 0) < LEAST(
			      $4::int,
			      CASE
			          WHEN (o.settings->>'max_concurrency') ~ '^[1-5]$'
			          THEN (o.settings->>'max_concurrency')::int
			          ELSE $4::int
			      END
			  )
			ORDER BY COALESCE(c.running_cnt, 0) ASC, j.created_at ASC
			FOR UPDATE OF j SKIP LOCKED
			LIMIT 1
		)
		UPDATE jobs j
		SET status = 'running',
		    locked_by = $2,
		    attempts = j.attempts + 1,
		    lease_expires_at = NOW() + $3::interval,
		    started_at = COALESCE(j.started_at, NOW()),
		    updated_at = NOW()
		FROM next_job
		WHERE j.id = next_job.id
		RETURNING j.id::text, j.organization_id::text, COALESCE(j.project_id::text, ''), COALESCE(j.requirement_id::text, ''),
		          j.queue_name, j.kind, j.title, j.payload, j.status, j.progress, j.attempts, j.max_attempts
	`, queueName, workerID, fmt.Sprintf("%d seconds", int(lease.Seconds())), defaultMaxConcurrency)

	var rec JobRecord
	err := row.Scan(
		&rec.ID, &rec.OrganizationID, &rec.ProjectID, &rec.RequirementID,
		&rec.QueueName, &rec.Kind, &rec.Title, &rec.Payload,
		&rec.Status, &rec.Progress, &rec.Attempts, &rec.MaxAttempts,
	)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, fmt.Errorf("抢占任务失败: %w", err)
	}
	return &rec, nil
}

// RenewLease 为当前 Worker 正在执行的任务续期租约，避免长耗时任务被误判为租约过期而重复领取。
func (q *PGQueue) RenewLease(ctx context.Context, jobID, workerID string, lease time.Duration) error {
	_, err := q.pool.Exec(ctx, `
		UPDATE jobs
		SET lease_expires_at = NOW() + $3::interval,
		    updated_at = NOW()
		WHERE id = $1::uuid AND locked_by = $2 AND status = 'running'
	`, jobID, workerID, fmt.Sprintf("%d seconds", int(lease.Seconds())))
	if err != nil {
		return fmt.Errorf("续期任务租约失败: %w", err)
	}
	return nil
}

// Complete 标记任务完成。
func (q *PGQueue) Complete(ctx context.Context, jobID string) error {
	_, err := q.pool.Exec(ctx, `
		UPDATE jobs SET status = 'succeeded', progress = 100, finished_at = NOW(), updated_at = NOW()
		WHERE id = $1::uuid
	`, jobID)
	if err != nil {
		return fmt.Errorf("更新任务完成状态失败: %w", err)
	}
	return nil
}

// Fail 根据重试次数标记任务重试或进入死信状态。
func (q *PGQueue) Fail(ctx context.Context, jobID string, errMsg string, retryDelay time.Duration) error {
	_, err := q.pool.Exec(ctx, `
		UPDATE jobs
		SET status = CASE WHEN attempts >= max_attempts THEN 'dead' ELSE 'queued' END,
		    last_error = $2,
		    run_after = NOW() + $3::interval,
		    locked_by = '',
		    updated_at = NOW()
		WHERE id = $1::uuid
	`, jobID, errMsg, fmt.Sprintf("%d seconds", int(retryDelay.Seconds())))
	if err != nil {
		return fmt.Errorf("更新任务失败状态失败: %w", err)
	}
	return nil
}
