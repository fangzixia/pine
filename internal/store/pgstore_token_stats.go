package store

import (
	"context"
)

type tokenTotals struct {
	input  int64
	output int64
}

// queryRequirementTokenStats 聚合某租户下各需求的真实 Token 用量（合并 requirement_runs 与实时 agent_sessions，确保运行中与完成后均准确）。
func (p *PGStore) queryRequirementTokenStats(ctx context.Context, orgID, projectID string) (map[string]tokenTotals, error) {
	stats := make(map[string]tokenTotals)

	runSQL := `
		SELECT rr.requirement_id::text, COALESCE(SUM(rr.token_input), 0), COALESCE(SUM(rr.token_output), 0)
		FROM requirement_runs rr
		JOIN requirements r ON r.id = rr.requirement_id AND r.deleted_at IS NULL
		WHERE rr.organization_id = $1::uuid`
	args := []any{orgID}
	if projectID != "" {
		runSQL += ` AND r.project_id = $2::uuid`
		args = append(args, projectID)
	}
	runSQL += ` GROUP BY rr.requirement_id`

	rows, err := p.pool.Query(ctx, runSQL, args...)
	if err != nil {
		return stats, err
	}
	for rows.Next() {
		var id string
		var inTok, outTok int64
		if rows.Scan(&id, &inTok, &outTok) == nil {
			stats[id] = tokenTotals{input: inTok, output: outTok}
		}
	}
	rows.Close()

	// 叠加 agent_sessions 中进行中会话的实时 Token，与已完成 runs 取较大值避免漏计或双计。
	sessSQL := `
		SELECT scope_id::text, COALESCE(MAX(total_input_tokens), 0), COALESCE(MAX(total_output_tokens), 0)
		FROM agent_sessions
		WHERE organization_id = $1::uuid AND scope_type = 'requirement'`
	sessArgs := []any{orgID}
	if projectID != "" {
		sessSQL += ` AND project_id = $2::uuid`
		sessArgs = append(sessArgs, projectID)
	}
	sessSQL += ` GROUP BY scope_id`

	sRows, err := p.pool.Query(ctx, sessSQL, sessArgs...)
	if err == nil {
		for sRows.Next() {
			var id string
			var inTok, outTok int64
			if sRows.Scan(&id, &inTok, &outTok) == nil {
				cur := stats[id]
				stats[id] = tokenTotals{
					input:  max(cur.input, inTok),
					output: max(cur.output, outTok),
				}
			}
		}
		sRows.Close()
	}

	// 叠加统一遥测表 ai_usage_events（覆盖分析/编码/体检/澄清等全阶段 AI 调用），取较大值平滑兼容历史数据。
	evSQL := `
		SELECT requirement_id::text, COALESCE(SUM(token_input), 0), COALESCE(SUM(token_output), 0)
		FROM ai_usage_events
		WHERE organization_id = $1::uuid AND requirement_id IS NOT NULL`
	evArgs := []any{orgID}
	if projectID != "" {
		evSQL += ` AND project_id = $2::uuid`
		evArgs = append(evArgs, projectID)
	}
	evSQL += ` GROUP BY requirement_id`
	if eRows, eErr := p.pool.Query(ctx, evSQL, evArgs...); eErr == nil {
		for eRows.Next() {
			var id string
			var inTok, outTok int64
			if eRows.Scan(&id, &inTok, &outTok) == nil {
				cur := stats[id]
				stats[id] = tokenTotals{
					input:  max(cur.input, inTok),
					output: max(cur.output, outTok),
				}
			}
		}
		eRows.Close()
	}
	return stats, nil
}

// queryProjectTokenStats 聚合某租户下各项目的总 Token 用量（包含项目下所有需求编码与所有部署代理的消耗）。
func (p *PGStore) queryProjectTokenStats(ctx context.Context, orgID string) (map[string]tokenTotals, error) {
	stats := make(map[string]tokenTotals)

	// 1. 先按需求维度聚合（合并 runs 与实时 session），再归集到 project_id。
	reqStats, err := p.queryRequirementTokenStats(ctx, orgID, "")
	if err != nil {
		return stats, err
	}
	rows, err := p.pool.Query(ctx, `
		SELECT id::text, project_id::text FROM requirements WHERE organization_id = $1::uuid AND deleted_at IS NULL
	`, orgID)
	if err == nil {
		for rows.Next() {
			var reqID, projID string
			if rows.Scan(&reqID, &projID) == nil {
				if rt, ok := reqStats[reqID]; ok {
					cur := stats[projID]
					stats[projID] = tokenTotals{
						input:  cur.input + rt.input,
						output: cur.output + rt.output,
					}
				}
			}
		}
		rows.Close()
	}

	// 2. 叠加项目下部署代理（scope_type = 'deployment'）消耗的 Token。
	dRows, err := p.pool.Query(ctx, `
		SELECT project_id::text, COALESCE(SUM(total_input_tokens), 0), COALESCE(SUM(total_output_tokens), 0)
		FROM agent_sessions
		WHERE organization_id = $1::uuid AND scope_type = 'deployment'
		GROUP BY project_id
	`, orgID)
	if err == nil {
		for dRows.Next() {
			var projID string
			var inTok, outTok int64
			if dRows.Scan(&projID, &inTok, &outTok) == nil {
				cur := stats[projID]
				stats[projID] = tokenTotals{
					input:  cur.input + inTok,
					output: cur.output + outTok,
				}
			}
		}
		dRows.Close()
	}

	// 3. 叠加项目级统一遥测表（覆盖项目风格编译、外部仓库探测、线上诊断等项目级 AI 调用）。
	if pRows, pErr := p.pool.Query(ctx, `
		SELECT project_id::text, COALESCE(SUM(token_input), 0), COALESCE(SUM(token_output), 0)
		FROM ai_usage_events
		WHERE organization_id = $1::uuid AND project_id IS NOT NULL
		GROUP BY project_id
	`, orgID); pErr == nil {
		for pRows.Next() {
			var projID string
			var inTok, outTok int64
			if pRows.Scan(&projID, &inTok, &outTok) == nil {
				cur := stats[projID]
				stats[projID] = tokenTotals{
					input:  max(cur.input, inTok),
					output: max(cur.output, outTok),
				}
			}
		}
		pRows.Close()
	}
	return stats, nil
}
