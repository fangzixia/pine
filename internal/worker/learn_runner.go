package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"pine/internal/agent"
	"pine/internal/domain"
	"pine/internal/engine/builtin"
	"pine/internal/engine/builtin/harness"
	"pine/internal/llm"
	"pine/internal/store"
)

const (
	// autoDreamMinInterval 是内置 Harness 常规交付后触发 Auto-Dream 跨会话巩固的最小时间间隔（对标 Claude Code 24h 门禁）。
	autoDreamMinInterval = 24 * time.Hour
	// autoDreamMinSessions 是触发 Auto-Dream 跨会话巩固的最小累计交付会话数（对标 Claude Code 5 sessions 门禁）。
	autoDreamMinSessions = 5
)

// spawnMemoryExtract 在内置 Harness 编码或深度验收刚结束时（服务端 Prompt Cache 仍处于热态）异步派生独立记忆提取代理，
// 不阻塞研发主流程、不污染父会话上下文，并通过项目级互斥锁与后台 Auto-Dream 串行化写入。
func (w *Worker) spawnMemoryExtract(ctx context.Context, orgID, projectID, requirementID, jobID, sourcePhase string, snapshot *harness.ForkSnapshot) {
	if w == nil || w.deps.Gateway == nil || w.deps.Repo == nil || snapshot == nil {
		return
	}
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(projectID) == "" {
		return
	}
	baseCtx := context.WithoutCancel(ctx)
	w.wg.Go(func() {
		w.withProjectMemoryLock(projectID, func() {
			extCtx, cancel := context.WithTimeout(baseCtx, 60*time.Second)
			defer cancel()
			extCtx = llm.WithUsageScope(extCtx, llm.UsageScope{
				OrganizationID: orgID,
				ProjectID:      projectID,
				RequirementID:  requirementID,
				JobID:          jobID,
				Phase:          "memory_extract",
			})

			extractor := builtin.NewMemoryExtractor(w.deps.Gateway)
			res, err := extractor.Extract(extCtx, builtin.MemoryExtractRequest{
				SourcePhase: sourcePhase,
				Snapshot:    snapshot,
			})
			if err != nil {
				if w.deps.Logger != nil {
					w.deps.Logger.WarnContext(extCtx, "后台热缓存记忆提取未完成",
						"project_id", projectID,
						"requirement_id", requirementID,
						"source_phase", sourcePhase,
						"error", err,
					)
				}
				return
			}
			if res == nil {
				return
			}
			if w.deps.Logger != nil {
				w.deps.Logger.InfoContext(extCtx, "后台热缓存记忆提取完成",
					"project_id", projectID,
					"requirement_id", requirementID,
					"source_phase", sourcePhase,
					"turns", res.Turns,
					"tool_calls", res.ToolCalls,
					"cache_hit_rate", res.CacheHitRate,
					"duration_ms", res.DurationMS,
				)
			}
			if jobID != "" && res.ToolCalls > 0 {
				msg := fmt.Sprintf("后台记忆提取代理已更新项目经验（%d 次调用 · 缓存命中 %.0f%%）", res.ToolCalls, res.CacheHitRate*100)
				if res.Summary != "" {
					msg += "：" + trimDigestText(res.Summary, 160)
				}
				_, _ = w.deps.Repo.AppendJobLog(extCtx, jobID, "ok", msg)
			}
		})
	})
}

// EnqueueAutoDreamIfDue 按 Claude Code Auto-Dream 三道门禁（无在途巩固 + 累计会话数达标 + 时间间隔达标）
// 决定是否为项目入队一次跨会话深度记忆巩固；用于内置 Harness 常规验收完成后的低频全局整理。
func (w *Worker) EnqueueAutoDreamIfDue(ctx context.Context, orgID, projectID, requirementID string) {
	if w == nil || w.deps.Repo == nil || strings.TrimSpace(orgID) == "" || strings.TrimSpace(projectID) == "" || strings.TrimSpace(requirementID) == "" {
		return
	}
	stats, err := w.deps.Repo.GetAutoDreamGateStats(ctx, orgID, projectID)
	if err != nil {
		if w.deps.Logger != nil {
			w.deps.Logger.WarnContext(ctx, "读取 Auto-Dream 门禁指标失败，跳过本次低频巩固", "project_id", projectID, "error", err)
		}
		return
	}
	// 门禁 1：同项目已有排队或执行中的 learn 任务，跳过避免并发覆盖。
	if stats.HasActiveLearnJob {
		return
	}
	// 门禁 2：自上次成功巩固以来累计完成会话数未达阈值，跳过。
	if stats.CompletedSessionsSince < autoDreamMinSessions {
		return
	}
	// 门禁 3：距上次成功巩固未满最小时间间隔，跳过。
	if stats.LastConsolidatedAt != nil && time.Since(*stats.LastConsolidatedAt) < autoDreamMinInterval {
		return
	}
	w.EnqueueLearn(ctx, orgID, projectID, requirementID, "auto_dream", "")
}

// EnqueueLearn 异步入队一次全自动后台记忆整理（Auto-Dream）任务，不阻塞需求主流程。
func (w *Worker) EnqueueLearn(ctx context.Context, orgID, projectID, requirementID, triggerReason, userFeedback string) {
	if w == nil || w.deps.Repo == nil || strings.TrimSpace(orgID) == "" || strings.TrimSpace(projectID) == "" || strings.TrimSpace(requirementID) == "" {
		return
	}
	// 无明确人工驳回反馈的常规触发若同项目已有在途 learn 任务，直接去重避免重复整理。
	if strings.TrimSpace(userFeedback) == "" {
		if stats, err := w.deps.Repo.GetAutoDreamGateStats(ctx, orgID, projectID); err == nil && stats.HasActiveLearnJob {
			return
		}
	}
	payload := map[string]any{
		"trigger_reason": triggerReason,
	}
	if fb := strings.TrimSpace(userFeedback); fb != "" {
		payload["user_feedback"] = fb
	}
	title := "AI 自主记忆整理"
	if reqDet, err := w.deps.Repo.GetRequirementDetail(ctx, orgID, requirementID); err == nil && reqDet != nil {
		title = fmt.Sprintf("AI 自主记忆整理 · #%d %s", reqDet.Requirement.SeqNumber, reqDet.Requirement.Title)
	}
	learnJob, err := w.deps.Repo.CreateJob(ctx, domain.Job{
		OrganizationID: orgID,
		ProjectID:      projectID,
		RequirementID:  requirementID,
		Kind:           "learn",
		Title:          title,
		Payload:        payload,
	})
	if err != nil {
		if w.deps.Logger != nil {
			w.deps.Logger.WarnContext(ctx, "入队自主记忆整理任务失败", "requirement_id", requirementID, "error", err)
		}
		return
	}
	w.Enqueue(ctx, learnJob.ID)
}

// runLearn 执行后台全自动记忆整理：汇总真实运行轨迹与验收证据，由 LearnAgent 演进项目级与组织级长期记忆。
func (w *Worker) runLearn(ctx context.Context, job domain.Job) {
	logFn := func(kind, text string) {
		_, _ = w.deps.Repo.AppendJobLog(ctx, job.ID, kind, text)
	}

	projDet, err := w.deps.Repo.GetProjectDetail(ctx, job.OrganizationID, job.ProjectID)
	if err != nil {
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, "读取项目失败: "+err.Error())
		return
	}
	reqDet, err := w.deps.Repo.GetRequirementDetail(ctx, job.OrganizationID, job.RequirementID)
	if err != nil {
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, "读取需求失败: "+err.Error())
		return
	}

	engineCfg := w.resolveSystemEngine(ctx, job.OrganizationID, projDet.Project)
	llmReq := w.resolveLLMRequestForEngine(ctx, job.OrganizationID, projDet.Project, engineCfg, "standard")
	if llmReq.ProviderType == "" || llmReq.ProviderType == "mock" {
		logFn("info", "未配置真实大模型渠道，已跳过本次后台记忆整理")
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
		return
	}

	triggerReason, _ := job.Payload["trigger_reason"].(string)
	if strings.TrimSpace(triggerReason) == "" {
		triggerReason = "verify_completed"
	}
	userFeedback, _ := job.Payload["user_feedback"].(string)

	digest := w.buildLearnExecutionDigest(ctx, job.OrganizationID, reqDet)
	learnCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	learnCtx = llm.WithUsageScope(learnCtx, llm.UsageScope{
		OrganizationID: job.OrganizationID,
		ProjectID:      job.ProjectID,
		RequirementID:  job.RequirementID,
		JobID:          job.ID,
		Phase:          "learn",
	})

	learner := agent.NewLearnAgent(w.deps.Gateway)
	var (
		res     *agent.LearnResult
		execErr error
	)
	w.withProjectMemoryLock(job.ProjectID, func() {
		res, execErr = learner.Execute(learnCtx, agent.LearnRequest{
			OrganizationID:    job.OrganizationID,
			ProjectID:         job.ProjectID,
			RequirementID:     job.RequirementID,
			ProjectName:       projDet.Project.Name,
			ProjectType:       projDet.Project.ProjectType,
			TechStack:         projDet.Project.TechStack,
			CurrentInstallCmd: projDet.Project.InstallCmd,
			CurrentBuildCmd:   projDet.Project.BuildCmd,
			CurrentTestCmd:    projDet.Project.TestCmd,
			RequirementTitle:  reqDet.Requirement.Title,
			TriggerReason:     triggerReason,
			ExecutionDigest:   digest,
			UserFeedback:      userFeedback,
			MemoryStore:       w.deps.Repo,
			OnBackfillRuntimeFacts: func(bctx context.Context, facts agent.ProjectRuntimeFacts) ([]string, error) {
				latestProj, perr := w.deps.Repo.GetProjectDetail(bctx, job.OrganizationID, job.ProjectID)
				if perr != nil || latestProj == nil {
					return nil, perr
				}
				patch := make(map[string]any)
				var applied []string
				if strings.TrimSpace(latestProj.Project.InstallCmd) == "" && facts.InstallCmd != "" {
					patch["install_cmd"] = facts.InstallCmd
					applied = append(applied, "install_cmd="+facts.InstallCmd)
				}
				if strings.TrimSpace(latestProj.Project.BuildCmd) == "" && facts.BuildCmd != "" {
					patch["build_cmd"] = facts.BuildCmd
					applied = append(applied, "build_cmd="+facts.BuildCmd)
				}
				if strings.TrimSpace(latestProj.Project.TestCmd) == "" && facts.TestCmd != "" {
					patch["test_cmd"] = facts.TestCmd
					applied = append(applied, "test_cmd="+facts.TestCmd)
				}
				if len(patch) == 0 {
					return nil, nil
				}
				if _, uerr := w.deps.Repo.UpdateProject(bctx, job.OrganizationID, job.ProjectID, patch); uerr != nil {
					return nil, uerr
				}
				return applied, nil
			},
			LLMRequest: llmReq,
			Timeout:    90 * time.Second,
			OnEvent: func(ev agent.Event) {
				logFn(ev.Kind, ev.Text)
			},
		})
	})
	if execErr != nil {
		logFn("err", "自主记忆整理未完成: "+execErr.Error())
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, execErr.Error())
		return
	}
	if res != nil && strings.TrimSpace(res.Summary) != "" {
		logFn("ok", "✓ 自主记忆整理完成："+res.Summary)
	}
	_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
}

// buildLearnExecutionDigest 从真实运行记录、任务日志高信号事件与验收报告中提炼紧凑的客观事实摘要。
func (w *Worker) buildLearnExecutionDigest(ctx context.Context, orgID string, reqDet *store.RequirementDetail) string {
	var sb strings.Builder
	req := reqDet.Requirement
	fmt.Fprintf(&sb, "需求 #%d：%s（状态：%s）\n", req.SeqNumber, req.Title, req.Status)

	if len(reqDet.Runs) > 0 {
		sb.WriteString("\n### 执行轮次与成本统计\n")
		for _, r := range reqDet.Runs {
			fmt.Fprintf(&sb, "- [%s] status=%s | tool_calls=%d | +%d/-%d | in=%d out=%d",
				r.Phase, r.Status, r.ToolCalls, r.Additions, r.Deletions, r.TokenInput, r.TokenOutput)
			if errMsg := strings.TrimSpace(r.ErrorMessage); errMsg != "" {
				fmt.Fprintf(&sb, " | err=%s", trimDigestText(errMsg, 180))
			}
			sb.WriteByte('\n')
		}
	}

	if len(reqDet.FileChanges) > 0 {
		sb.WriteString("\n### 最终代码变更\n")
		for i, fc := range reqDet.FileChanges {
			if i >= 25 {
				fmt.Fprintf(&sb, "- ...（共 %d 个文件）\n", len(reqDet.FileChanges))
				break
			}
			fmt.Fprintf(&sb, "- %s（%s，+%d/-%d）\n", fc.Path, fc.ChangeType, fc.Additions, fc.Deletions)
		}
	}

	if len(reqDet.Reports) > 0 {
		rep := reqDet.Reports[0]
		sb.WriteString("\n### 最新验收与独立核验结论\n")
		if s := strings.TrimSpace(rep.AIChangeSummary); s != "" {
			fmt.Fprintf(&sb, "变更总结：%s\n", trimDigestText(s, 800))
		}
		if len(rep.GateResults) > 0 {
			if cv, ok := rep.GateResults["criteria_verification"]; ok {
				if raw, err := json.Marshal(cv); err == nil {
					fmt.Fprintf(&sb, "独立验收核验明细：%s\n", trimDigestText(string(raw), 3000))
				}
			}
			if raw, err := json.Marshal(map[string]any{
				"build_ok":      rep.GateResults["build_ok"],
				"test_ok":       rep.GateResults["test_ok"],
				"unverified":    rep.GateResults["unverified"],
				"auto_detected": rep.GateResults["auto_detected"],
			}); err == nil {
				fmt.Fprintf(&sb, "自动化门禁状态：%s\n", string(raw))
			}
		}
	}

	if sess, serr := w.deps.Repo.GetAgentSessionByScope(ctx, orgID, "requirement", req.ID); serr == nil {
		if sm := strings.TrimSpace(sess.SummaryMarkdown); sm != "" {
			sb.WriteString("\n### 编码会话交付与压缩摘要\n")
			sb.WriteString(trimDigestText(sm, 2500))
			sb.WriteByte('\n')
		}
	}

	// 从最近关联的 develop/test 任务日志中提取高信号事件（人工纠偏、报错、压缩、验证通过的关键命令）。
	if jobs, err := w.deps.Repo.ListJobs(ctx, orgID); err == nil {
		var related []domain.Job
		for _, j := range jobs {
			if j.RequirementID == req.ID && j.Kind != "learn" {
				related = append(related, j)
			}
		}
		// ListJobs 通常按创建时间倒序，只取最近 3 个非 learn 任务。
		if len(related) > 3 {
			related = related[:3]
		}
		var steerLines, errLines, cmdHighlights, compactLines []string
		for _, j := range related {
			_, logs, lerr := w.deps.Repo.GetJobWithLogs(ctx, orgID, j.ID, 0)
			if lerr != nil {
				continue
			}
			for idx, l := range logs {
				txt := trimDigestText(strings.ReplaceAll(strings.TrimSpace(l.Text), "\n", " "), 220)
				switch l.Kind {
				case "steer":
					if len(steerLines) < 10 {
						steerLines = append(steerLines, fmt.Sprintf("[%s] %s", j.Kind, txt))
					}
				case "err":
					if len(errLines) < 20 {
						errLines = append(errLines, fmt.Sprintf("[%s] %s", j.Kind, txt))
					}
				case "compact":
					if len(compactLines) < 6 {
						compactLines = append(compactLines, fmt.Sprintf("[%s] %s", j.Kind, txt))
					}
				case "cmd":
					// 优先保留测试/构建/启动/预览类命令，同时标出紧随其后的退出状态。
					low := strings.ToLower(txt)
					if len(cmdHighlights) < 20 && (strings.Contains(low, "test") || strings.Contains(low, "build") || strings.Contains(low, "serve") || strings.Contains(low, "start") || strings.Contains(low, "preview") || strings.Contains(low, "lint") || strings.Contains(low, "pytest") || strings.Contains(low, "cargo")) {
						status := ""
						if idx+1 < len(logs) && (logs[idx+1].Kind == "ok" || logs[idx+1].Kind == "err") {
							status = " => " + trimDigestText(strings.ReplaceAll(logs[idx+1].Text, "\n", " "), 90)
						}
						cmdHighlights = append(cmdHighlights, fmt.Sprintf("[%s] %s%s", j.Kind, txt, status))
					}
				}
			}
		}
		if len(steerLines) > 0 {
			sb.WriteString("\n### 用户运行中实时纠偏指令\n")
			for _, line := range steerLines {
				sb.WriteString("- " + line + "\n")
			}
		}
		if len(compactLines) > 0 {
			sb.WriteString("\n### 上下文压缩记录\n")
			for _, line := range compactLines {
				sb.WriteString("- " + line + "\n")
			}
		}
		if len(errLines) > 0 {
			sb.WriteString("\n### 执行期关键报错\n")
			for _, line := range errLines {
				sb.WriteString("- " + line + "\n")
			}
		}
		if len(cmdHighlights) > 0 {
			sb.WriteString("\n### 关键构建/测试/预览命令记录\n")
			for _, line := range cmdHighlights {
				sb.WriteString("- " + line + "\n")
			}
		}
	}
	return sb.String()
}

func trimDigestText(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "…"
}
