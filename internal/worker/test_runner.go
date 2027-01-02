// 自动化门禁测试、独立验收（runTest）与构建交付产物落盘。
package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"pine/internal/agent"
	"pine/internal/domain"
	"pine/internal/engine/builtin"
	"pine/internal/llm"
	"pine/internal/sandbox"
	"pine/internal/storage"
	"pine/internal/testgate"
)

func (w *Worker) runTest(ctx context.Context, job domain.Job) {
	logFn := func(kind, text string) {
		_, _ = w.deps.Repo.AppendJobLog(ctx, job.ID, kind, text)
	}
	handleTestCanceled := func() bool {
		if !w.isRunCanceled(ctx, job.OrganizationID, job.RequirementID, job.ID) {
			return false
		}
		cleanCtx, cleanCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cleanCancel()
		_, _ = w.deps.Repo.AppendJobLog(cleanCtx, job.ID, "info", "测试与验收任务已按用户请求停止")
		_ = w.deps.Repo.UpdateJobState(cleanCtx, job.ID, "canceled", 100, "用户已停止测试任务")
		return true
	}
	if handleTestCanceled() {
		return
	}

	projDet, err := w.deps.Repo.GetProjectDetail(ctx, job.OrganizationID, job.ProjectID)
	if err != nil {
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, err.Error())
		return
	}
	reqDet, err := w.deps.Repo.GetRequirementDetail(ctx, job.OrganizationID, job.RequirementID)
	if err != nil {
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, err.Error())
		return
	}

	sbxID, _ := job.Payload["sandbox_id"].(string)
	if sbxID == "" {
		w.mu.Lock()
		sbxID = w.activeSbx[job.RequirementID]
		w.mu.Unlock()
	}
	runID, _ := job.Payload["run_id"].(string)
	commitSHA, _ := job.Payload["commit_sha"].(string)
	summary, _ := job.Payload["summary"].(string)

	driverName := w.resolveSandboxDriver(ctx, job.OrganizationID)
	sbx, err := w.deps.Sandbox.Driver(driverName)
	if err != nil {
		sbx, _ = w.deps.Sandbox.Driver("")
	}

	workDir, _ := job.Payload["work_dir"].(string)
	if strings.TrimSpace(workDir) == "" {
		workDir = "/workspace"
	}

	start := time.Now()
	// 默认视为“未验证”，只有沙箱真实执行门禁且通过后才置为通过，避免无沙箱时门禁空转假成功。
	report := &testgate.GateReport{
		Passed:          false,
		BuildOK:         false,
		TestOK:          false,
		BaselineOK:      false,
		ErrorOutput:     "未找到可用的隔离沙箱，无法完成自动化基线与构建校验",
		BusinessSummary: "当前未检测到可用的运行环境，自动化自测未能执行。",
	}
	if sbx != nil && sbxID != "" {
		// 从可信 Git 基线（需求基线提交或远端默认分支跟踪引用）提取 tests/baseline 文件哈希；
		// 无法获得可信基线或工作目录无法被宿主读取时返回空表，由门禁退回路径规则并在日志中说明。
		baselineHashes := w.collectBaselineHashes(ctx, sbx, sbxID, workDir, projDet.Project, reqDet.Requirement, logFn)
		report, err = w.deps.Gate.Run(ctx, sbx, buildGateSpec(sbxID, workDir, projDet, reqDet, baselineHashes), logFn)
		if handleTestCanceled() {
			return
		}
		if err != nil {
			report = &testgate.GateReport{Passed: false, ErrorOutput: err.Error(), BusinessSummary: "自动化自测执行异常：" + err.Error()}
		}
	} else {
		logFn("err", "未找到可用的隔离沙箱，验收门禁无法执行")
	}
	if handleTestCanceled() {
		return
	}

	durMS := time.Since(start).Milliseconds()
	status := "passed"
	if report.Unverified {
		status = "unverified"
		logFn("info", "⚠️ "+report.ErrorOutput)
	} else if !report.Passed {
		status = "failed"
		logFn("err", "自动化自测未通过: "+report.ErrorOutput)
	} else {
		logFn("ok", "✓ "+report.BusinessSummary)
	}

	passedCount, failedCount, totalCount := report.PassedCount, report.FailedCount, report.TotalCount
	if totalCount == 0 {
		switch status {
		case "passed":
			passedCount, failedCount, totalCount = 1, 0, 1
		case "failed":
			passedCount, failedCount, totalCount = 0, 1, 1
		}
	}

	if runID != "" {
		var suites []map[string]any
		if len(report.Checks) > 0 {
			suites = make([]map[string]any, 0, len(report.Checks))
			for _, ck := range report.Checks {
				suites = append(suites, map[string]any{
					"id":          ck.ID,
					"name":        ck.Title,
					"category":    ck.Category,
					"status":      ck.Status,
					"summary":     ck.Summary,
					"duration_ms": ck.DurationMS,
					"command":     ck.Command,
					"output":      ck.Output,
				})
			}
		} else {
			suites = []map[string]any{
				{
					"name":        "自动化自测检查",
					"status":      status,
					"summary":     report.BusinessSummary,
					"build_ok":    report.BuildOK,
					"test_ok":     report.TestOK,
					"baseline_ok": report.BaselineOK,
					"unverified":  report.Unverified,
					"error":       report.ErrorOutput,
				},
			}
		}
		_, _ = w.deps.Repo.SaveTestRun(ctx, domain.TestRun{
			RequirementID: job.RequirementID,
			RunID:         runID,
			Attempt:       max(1, reqDet.Requirement.CurrentRound),
			Status:        status,
			Passed:        passedCount,
			Failed:        failedCount,
			Total:         totalCount,
			Suites:        suites,
			DurationMS:    durMS,
		})
	}

	profile, profileOK := domain.ProfileForProjectType(projDet.Project.ProjectType)
	if !profileOK {
		msg := fmt.Sprintf("项目类型（%s）未明确或不受支持，无法确定验收与部署方式，请先在项目设置中明确项目类型", projDet.Project.ProjectType)
		logFn("err", "✗ "+msg)
		_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusFailed, "", "")
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, msg)
		return
	}
	previewURL := ""
	staticRoot := ""
	previewServiceURL := ""
	autoPreview := w.shouldAutoPreview(ctx, job.OrganizationID)
	if autoPreview && w.deps.Preview != nil && profile.SupportsWebPreview {
		if strings.HasPrefix(report.PreviewURL, "http") {
			if rerr := w.deps.Preview.Register(ctx, job.OrganizationID, job.RequirementID, report.PreviewURL); rerr != nil {
				logFn("err", "✗ 持久化需求预览路由失败: "+rerr.Error())
			}
			if sbxID != "" {
				if rerr := w.deps.Preview.Register(ctx, job.OrganizationID, sbxID, report.PreviewURL); rerr != nil {
					logFn("err", "✗ 持久化沙箱预览路由失败: "+rerr.Error())
				}
			}
			previewURL = "/preview/" + job.RequirementID + "/"
		} else if sr := findWorkspaceStaticPreviewDir(workDir, projDet.Project.Repositories); sr != "" {
			staticRoot = sr
			if rerr := w.deps.Preview.RegisterStaticDir(ctx, job.OrganizationID, job.RequirementID, staticRoot); rerr != nil {
				logFn("err", "✗ 持久化静态预览路由失败: "+rerr.Error())
			}
			previewURL = "/preview/" + job.RequirementID + "/"
			logFn("ok", "✓ 检测到可预览静态页面目录，已自动挂载预览: "+staticRoot)
		}
	}
	// 动态 Web / 后端服务：按组织 auto_preview 配置在验收阶段自动启动真实应用进程，
	// 返回可达地址用于无头体检、人工预览与服务试跑；静态项目无需额外进程。
	if autoPreview && staticRoot == "" && sbx != nil && sbxID != "" && (profile.SupportsWebPreview || profile.Type == "backend") {
		startCmd, appPort, healthPath := detectRuntimeStartSpec(ctx, sbx, sbxID, projDet, profile)
		if startCmd != "" {
			envMap, _ := w.resolveProjectRuntimeEnv(ctx, job.OrganizationID, job.ProjectID, projDet.EnvVars)
			runCtx, cancelRun := context.WithTimeout(ctx, 45*time.Second)
			internalURL, serr := sbx.StartApp(runCtx, sbxID, sandbox.StartAppSpec{
				StartCmd:   startCmd,
				AppPort:    appPort,
				HealthPath: healthPath,
				Env:        envMap,
			})
			cancelRun()
			if serr != nil || !strings.HasPrefix(internalURL, "http") {
				if serr != nil {
					logFn("err", "✗ 启动应用运行环境失败: "+serr.Error())
				}
			} else {
				previewServiceURL = internalURL
				report.PreviewURL = internalURL
				if w.deps.Preview != nil {
					if rerr := w.deps.Preview.Register(ctx, job.OrganizationID, job.RequirementID, internalURL); rerr != nil {
						logFn("err", "✗ 持久化需求预览路由失败: "+rerr.Error())
					}
					if rerr := w.deps.Preview.Register(ctx, job.OrganizationID, sbxID, internalURL); rerr != nil {
						logFn("err", "✗ 持久化沙箱预览路由失败: "+rerr.Error())
					}
					previewURL = "/preview/" + job.RequirementID + "/"
				}
				logFn("ok", "✓ 已在隔离环境启动应用服务: "+startCmd)
			}
		}
	}

	// 按项目形态全部分流执行专项运行时体检（4 类项目各走专属验收校验管道）：
	// - web     : 真实无头 Chromium 打开与双端截图体检，用户在真实页面预览中人工验收
	// - cli     : 自动探测入口并运行 --help 命令集冒烟体检，构建产物持久化为可下载交付物
	// - backend : 自动扫描接口路由声明并关联测试通过状态，用户通过 HTTP 接口试调复核
	// - desktop : 识别桌面端框架与安装包/可执行产物，安装包持久化为可下载交付物
	var (
		screenshotPaths     []string
		cliVerification     *testgate.CLIVerifyResult
		backendVerification *testgate.BackendVerifyResult
		desktopVerification *testgate.DesktopVerifyResult
	)
	if report.Passed || report.Unverified {
		switch profile.Type {
		case "web":
			if strings.HasPrefix(report.PreviewURL, "http") || staticRoot != "" {
				artifactDir, aerr := storage.ArtifactDir(job.OrganizationID)
				if aerr != nil {
					logFn("err", "✗ 解析验收产物持久化目录失败: "+aerr.Error())
					artifactDir = ""
				}
				vis := testgate.RunVisualSmokeCheck(ctx, report.PreviewURL, staticRoot, artifactDir, job.RequirementID)
				if vis.Check.Title != "" {
					report.Checks = append(report.Checks, vis.Check)
					report.Artifacts = append(report.Artifacts, vis.Artifacts...)
					screenshotPaths = append(screenshotPaths, vis.ScreenshotPaths...)
					switch vis.Check.Status {
					case "passed":
						logFn("ok", "✓ "+vis.Check.Summary)
					case "failed":
						logFn("err", "⚠️ "+vis.Check.Summary)
					}
				}
			}
		case "cli":
			cliRes := testgate.RunCLISmokeCheck(ctx, sbx, sbxID, workDir)
			cliVerification = &cliRes
			if cliRes.Check.Title != "" {
				report.Checks = append(report.Checks, cliRes.Check)
				switch cliRes.Check.Status {
				case "passed":
					logFn("ok", "✓ "+cliRes.Check.Summary)
				case "failed":
					logFn("err", "⚠️ "+cliRes.Check.Summary)
				}
			}
			deliverables, derr := w.persistBuildDeliverables(ctx, sbx, sbxID, job.OrganizationID, job.RequirementID, workDir, "cli", nil)
			if derr != nil {
				logFn("err", "✗ 保存 CLI 构建产物失败: "+derr.Error())
			} else if len(deliverables) > 0 {
				report.Artifacts = append(report.Artifacts, deliverables...)
				logFn("ok", fmt.Sprintf("✓ 已归档 %d 个可下载构建产物，用户可在验收台直接下载", len(deliverables)))
			}
		case "backend":
			// 仅传入真实可达的 http(s) 服务地址；优先使用沙箱 StartApp 返回的内部地址，
			// 避免把 /preview/... 相对路由或未启动服务的空地址误当探测目标。
			probeBaseURL := backendProbeBaseURL(previewServiceURL, report.PreviewURL)
			beRes := testgate.RunBackendProbeCheck(ctx, sbx, sbxID, workDir, probeBaseURL, report.TestOK)
			backendVerification = &beRes
			if beRes.Check.Title != "" {
				report.Checks = append(report.Checks, beRes.Check)
				switch beRes.Check.Status {
				case "passed":
					logFn("ok", "✓ "+beRes.Check.Summary)
				case "failed":
					logFn("err", "⚠️ "+beRes.Check.Summary)
				default:
					logFn("info", "⚠️ "+beRes.Check.Summary)
				}
			}
		case "desktop":
			dtRes := testgate.RunDesktopArtifactCheck(ctx, sbx, sbxID, workDir)
			desktopVerification = &dtRes
			if dtRes.Check.Title != "" {
				report.Checks = append(report.Checks, dtRes.Check)
				logFn("ok", "✓ "+dtRes.Check.Summary)
			}
			deliverables, derr := w.persistBuildDeliverables(ctx, sbx, sbxID, job.OrganizationID, job.RequirementID, workDir, "desktop", dtRes.Artifacts)
			if derr != nil {
				logFn("err", "✗ 保存桌面端安装包失败: "+derr.Error())
			} else if len(deliverables) > 0 {
				report.Artifacts = append(report.Artifacts, deliverables...)
				logFn("ok", fmt.Sprintf("✓ 已归档 %d 个可下载桌面端构建产物，用户可在验收台直接下载", len(deliverables)))
			}
		}
	}

	verifyAutoFixRound := payloadAutoFixRound(job.Payload)

	// 自动化门禁通过，或项目未配置构建/测试命令（标记为未验证，交由人工验收环境兜底）时，进入人工验收阶段。
	if report.Passed || report.Unverified {
		if runID != "" {
			gateResults := map[string]any{
				"build_ok":            report.BuildOK,
				"test_ok":             report.TestOK,
				"baseline_ok":         report.BaselineOK,
				"unverified":          report.Unverified,
				"auto_detected":       report.AutoDetected,
				"business_summary":    report.BusinessSummary,
				"checks":              report.Checks,
				"preview_service_url": previewServiceURL,
				"project_type":        profile.Type,
			}
			if cliVerification != nil && len(cliVerification.Samples) > 0 {
				gateResults["cli_verification"] = cliVerification.Samples
			}
			if backendVerification != nil {
				gateResults["api_verification"] = backendVerification
			}
			if desktopVerification != nil {
				gateResults["desktop_verification"] = desktopVerification
			}
			// 独立验收测试智能体（Verify Agent）：与编码智能体完全隔离，按客观门禁与改动规模分级执行
			// （Tier 1 单轮快速审阅 → Tier 2 只读沙箱深度核验），客观核验验收标准与严重视觉缺陷。
			var verifyRes *agent.VerifyResult
			if strings.TrimSpace(reqDet.Requirement.AcceptanceCriteria) != "" || (profile.SupportsVisualCheck && len(screenshotPaths) > 0) {
				changedPaths, codeDiff, diffTruncated, changedLines, hasCorePath := buildVerifyDiffContext(reqDet.FileChanges, runID, 12000)
				gateSummary := buildVerifyGateSummary(report)
				gateEvidence := ""
				if rawDetails, jerr := json.Marshal(map[string]any{
					"passed":       report.Passed,
					"unverified":   report.Unverified,
					"build_ok":     report.BuildOK,
					"test_ok":      report.TestOK,
					"baseline_ok":  report.BaselineOK,
					"error_output": report.ErrorOutput,
					"details":      report.Details,
				}); jerr == nil {
					gateEvidence = string(rawDetails)
				}
				styleSpecMD := ""
				if projDet.Style != nil {
					styleSpecMD = projDet.Style.CompiledSpecMD
				}
				engineCfg := w.resolveSystemEngine(ctx, job.OrganizationID, projDet.Project)
				llmReq := w.resolveLLMRequestForEngine(ctx, job.OrganizationID, projDet.Project, engineCfg, "standard")
				engineReady := engineCfg.IsReady(llmReq)
				const verifyTimeout = 3 * time.Minute
				verifyCtx, cancelVerify := context.WithTimeout(ctx, verifyTimeout+10*time.Second)
				verifyCtx = llm.WithUsageScope(verifyCtx, llm.UsageScope{
					OrganizationID: job.OrganizationID,
					ProjectID:      job.ProjectID,
					RequirementID:  job.RequirementID,
					JobID:          job.ID,
					Phase:          "verify",
				})
				reqDesc := reqDet.Requirement.ClarifiedPRD
				if strings.TrimSpace(reqDesc) == "" {
					reqDesc = reqDet.Requirement.Description
				}
				verifyMemIndex := builtin.BuildMemoryIndex(ctx, w.deps.Repo, job.OrganizationID, job.ProjectID, "verify")
				var verr error
				verifyRes, verr = agent.NewVerifyAgent(w.deps.Gateway).Execute(verifyCtx, agent.VerifyRequest{
					ProjectName:            projDet.Project.Name,
					ProjectType:            projDet.Project.ProjectType,
					RequirementTitle:       reqDet.Requirement.Title,
					RequirementDescription: reqDesc,
					StyleSpecMD:            styleSpecMD,
					AcceptanceCriteria:     reqDet.Requirement.AcceptanceCriteria,
					ChangedFiles:           changedPaths,
					CodeDiff:               codeDiff,
					CodeDiffTruncated:      diffTruncated,
					ChangedLineCount:       changedLines,
					HasCorePathChange:      hasCorePath,
					GateFullyVerified:      report.FullyVerified(),
					GateSummary:            gateSummary,
					GateEvidence:           gateEvidence,
					ScreenshotPaths:        screenshotPaths,
					PreviewServiceURL:      previewServiceURL,
					SupportsVisualCheck:    profile.SupportsVisualCheck && len(screenshotPaths) > 0,
					Sandbox:                sbx,
					SandboxID:              sbxID,
					OrganizationID:         job.OrganizationID,
					ProjectID:              job.ProjectID,
					RequirementID:          job.RequirementID,
					MemoryIndex:            verifyMemIndex,
					MemoryStore:            w.deps.Repo,
					Engine:                 engineCfg,
					LLMRequest:             llmReq,
					Timeout:                verifyTimeout,
					OnEvent: func(ev agent.Event) {
						logFn(ev.Kind, "[独立验收] "+ev.Text)
					},
				})
				cancelVerify()
				if handleTestCanceled() {
					return
				}
				// 内置 Harness 深度验收刚结束、Prompt Cache 尚热时，异步派生独立记忆提取代理（外部引擎 Snapshot 为 nil，不受影响）。
				if verifyRes != nil && verifyRes.MemoryForkSnapshot != nil {
					w.spawnMemoryExtract(ctx, job.OrganizationID, job.ProjectID, job.RequirementID, job.ID, "verify", verifyRes.MemoryForkSnapshot)
				}
				if verr != nil {
					logFn("err", fmt.Sprintf("⚠ 独立验收智能体未能完成核验（已保留客观门禁结果，请重点人工复核）：%v", verr))
				}
				if engineReady {
					if verifyRes != nil && verifyRes.Report != nil {
						gateResults["criteria_verification"] = verifyRes.Report
						logFn("ok", "✓ 独立验收智能体核验完成："+verifyRes.Report.Summary)
					} else {
						status := "error"
						failSummary := "独立验收智能体执行异常，未能生成结构化核验结论；本次已保留客观门禁结果，请在验收台人工复核。"
						if errors.Is(verr, context.DeadlineExceeded) {
							status = "timed_out"
							failSummary = "独立验收智能体在时限内未完成结论提交（已超时）；本次已保留客观门禁结果，请在验收台重点人工复核。"
						} else if verr != nil && strings.Contains(verr.Error(), "预算上限") {
							status = "budget_exceeded"
							failSummary = "独立验收智能体触及单次 Token 预算上限自动熔断，未完成全部核验；本次已保留客观门禁结果，请在验收台重点人工复核。"
						} else if verr != nil {
							failSummary = fmt.Sprintf("独立验收智能体执行异常（%s）；本次已保留客观门禁结果，请在验收台人工复核。", truncateLogText(verr.Error(), 240))
						}
						gateResults["criteria_verification"] = &agent.VerifyReportSummary{
							Passed:             false,
							Status:             status,
							Tier:               "deep_verify",
							Summary:            failSummary,
							VerificationMethod: "mixed",
						}
					}
					if verifyRes != nil && verifyRes.UIReview != nil {
						gateResults["ui_review"] = verifyRes.UIReview
						logFn("ok", fmt.Sprintf("✓ 独立验收智能体界面视觉体检完成：%d 分（%s）", verifyRes.UIReview.Score, verifyRes.UIReview.Verdict))
					}
				}
			}
			savedRep, rerr := w.deps.Repo.SaveAcceptanceReport(ctx, domain.AcceptanceReport{
				OrganizationID:  job.OrganizationID,
				RequirementID:   job.RequirementID,
				RunID:           runID,
				SandboxID:       sbxID,
				RoundNo:         max(1, reqDet.Requirement.CurrentRound),
				GitCommitSHA:    commitSHA,
				PreviewURL:      previewURL,
				AIChangeSummary: summary,
				GateResults:     gateResults,
				Decision:        "pending",
			})
			if rerr == nil && savedRep.ID != "" {
				for _, art := range report.Artifacts {
					art.ReportID = savedRep.ID
					if _, aerr := w.deps.Repo.SaveAcceptanceArtifact(ctx, job.OrganizationID, art); aerr != nil && w.deps.Logger != nil {
						w.deps.Logger.WarnContext(ctx, "保存验收产物记录失败", "requirement_id", job.RequirementID, "artifact", art.Name, "error", aerr)
					}
				}
			}

			// 构建阶段自检自修闭环：当独立验收智能体发现验收标准未通过或存在高严重度视觉缺陷时，
			// 自动退回编码智能体修复；两条自动修复分支统一受 maxAutoFixRounds 限制并逐轮递增轮次，达到上限后标记失败交人工处理。
			if verifyRes != nil && (verifyRes.HasFailedChecks || verifyRes.HasHighVisualIssue) &&
				w.shouldAutoFix(ctx, job.OrganizationID) &&
				w.hasReadySystemEngine(ctx, job.OrganizationID, projDet.Project) {
				roundNo := max(1, reqDet.Requirement.CurrentRound)
				nextRound, allowed := nextAutoFixRound(verifyAutoFixRound)
				if !allowed {
					detail := strings.TrimSpace(report.ErrorOutput)
					if detail == "" {
						detail = strings.TrimSpace(verifyRes.FixInstruction)
					}
					if detail == "" && verifyRes.Report != nil {
						detail = strings.TrimSpace(verifyRes.Report.Summary)
					}
					limitMsg := autoFixLimitMessage(detail)
					logFn("err", "✗ "+limitMsg)
					_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusFailed, commitSHA, sbxID)
					_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, limitMsg)
					w.EnqueueLearn(ctx, job.OrganizationID, job.ProjectID, job.RequirementID, "verify_failed", "")
					return
				}
				logFn("cmd", fmt.Sprintf("独立验收智能体发现待修复缺陷，已触发构建阶段自动回炉修复（第 %d 轮，自动修复上限 %d 轮）", nextRound, maxAutoFixRounds))
				_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusDeveloping, commitSHA, sbxID)
				_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
				if fixJob, jerr := w.deps.Repo.CreateJob(ctx, domain.Job{
					OrganizationID: job.OrganizationID,
					ProjectID:      job.ProjectID,
					RequirementID:  job.RequirementID,
					Kind:           "develop",
					Title:          fmt.Sprintf("AI 独立自检自修 (第 %d 轮) · #%d %s", roundNo+1, reqDet.Requirement.SeqNumber, reqDet.Requirement.Title),
					Payload: map[string]any{
						"instruction":          verifyRes.FixInstruction,
						"verify_autofix_round": nextRound,
					},
				}); jerr == nil {
					w.Enqueue(ctx, fixJob.ID)
				}
				return
			}
		}
		// 进入人工验收阶段前再次检查用户是否已取消，防止竞态覆盖 cancelled 状态。
		if handleTestCanceled() {
			return
		}
		// 进入人工验收阶段：验收环境保活 7 天，确保验收期内不因空闲被回收。
		w.retainSandbox(ctx, job.OrganizationID, job.RequirementID, sbxID, 7*24*time.Hour)
		if sbxID != "" {
			w.touchSandbox(sbxID)
		}
		_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusReviewing, commitSHA, sbxID)
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
		if !w.resolveSystemEngine(ctx, job.OrganizationID, projDet.Project).IsExternal() {
			w.EnqueueAutoDreamIfDue(ctx, job.OrganizationID, job.ProjectID, job.RequirementID)
		} else {
			w.EnqueueLearn(ctx, job.OrganizationID, job.ProjectID, job.RequirementID, "verify_completed", "")
		}
		if w.deps.Notifier != nil {
			reviewBody := fmt.Sprintf("项目「%s」的需求「%s」已完成开发与验收标准核验，点击进入验收确认。", projDet.Project.Name, reqDet.Requirement.Title)
			w.deps.Notifier.Send(ctx, job.OrganizationID, domain.NotifyEventReviewReady,
				fmt.Sprintf("需求 #%d 已就绪，请验收", reqDet.Requirement.SeqNumber),
				reviewBody,
				"requirement", job.RequirementID)
		}
	} else {
		if handleTestCanceled() {
			return
		}
		// 测试失败自动修复策略：受统一轮次上限 maxAutoFixRounds 约束，达到上限后停止自动修复并标记失败，避免无限循环消耗额度。
		roundNo := max(1, reqDet.Requirement.CurrentRound)
		canAutoFix := w.shouldAutoFix(ctx, job.OrganizationID) && w.hasReadySystemEngine(ctx, job.OrganizationID, projDet.Project)
		if canAutoFix {
			nextRound, allowed := nextAutoFixRound(verifyAutoFixRound)
			if !allowed {
				limitMsg := autoFixLimitMessage(report.ErrorOutput)
				logFn("err", "✗ "+limitMsg)
				_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusFailed, commitSHA, sbxID)
				_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, limitMsg)
				w.EnqueueLearn(ctx, job.OrganizationID, job.ProjectID, job.RequirementID, "verify_failed", "")
				return
			}
			logFn("cmd", fmt.Sprintf("最终客观门禁未通过，正在把失败报告送回同一会话与沙箱继续修复（第 %d 轮，自动修复上限 %d 轮）", nextRound, maxAutoFixRounds))
			_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusDeveloping, commitSHA, sbxID)
			_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, report.ErrorOutput)
			if fixJob, jerr := w.deps.Repo.CreateJob(ctx, domain.Job{
				OrganizationID: job.OrganizationID,
				ProjectID:      job.ProjectID,
				RequirementID:  job.RequirementID,
				Kind:           "develop",
				Title:          fmt.Sprintf("AI 门禁自愈修复 (第 %d 轮) · #%d %s", roundNo+1, reqDet.Requirement.SeqNumber, reqDet.Requirement.Title),
				Payload: map[string]any{
					"instruction":          "最终客观验收门禁未通过，请结合已有上下文与以下报错定位并修复代码，修复后自测验证：\n" + report.ErrorOutput,
					"verify_autofix_round": nextRound,
				},
			}); jerr == nil {
				w.Enqueue(ctx, fixJob.ID)
			}
			return
		}
		_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusFailed, commitSHA, sbxID)
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, report.ErrorOutput)
		w.EnqueueLearn(ctx, job.OrganizationID, job.ProjectID, job.RequirementID, "verify_failed", "")
	}
}

// maxDeliverableArtifactBytes 限制单个可下载交付产物的体积上限，避免异常大文件拖垮产物存储。
const maxDeliverableArtifactBytes = 300 << 20

// persistBuildDeliverables 将 CLI 构建产物或桌面端安装包复制到租户隔离的持久化产物目录，
// 同时兼容本地宿主机目录与 Docker 容器内工作区，返回可写入验收报告的产物记录（Kind=deliverable）。
func (w *Worker) persistBuildDeliverables(ctx context.Context, sbx sandbox.Provider, sbxID, orgID, requirementID, workDir, projectType string, desktopArtifacts []testgate.DesktopDeliverable) ([]domain.AcceptanceArtifact, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(workDir) == "" && (sbx == nil || strings.TrimSpace(sbxID) == "") {
		return nil, nil
	}
	type deliverableCandidate struct {
		relPath   string
		sizeBytes int64
		valid     bool
	}
	var candidates []deliverableCandidate
	switch projectType {
	case "desktop":
		for _, a := range desktopArtifacts {
			candidates = append(candidates, deliverableCandidate{relPath: a.RelPath, sizeBytes: a.SizeBytes, valid: a.Valid})
		}
	case "cli":
		for _, d := range testgate.DiscoverCLIDeliverables(ctx, sbx, sbxID, workDir) {
			candidates = append(candidates, deliverableCandidate{relPath: d.RelPath, sizeBytes: d.SizeBytes, valid: true})
		}
	default:
		return nil, nil
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	artifactDir, err := storage.ArtifactDir(orgID)
	if err != nil {
		return nil, fmt.Errorf("解析验收产物目录失败: %w", err)
	}
	if err := os.MkdirAll(artifactDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建验收产物目录失败: %w", err)
	}
	hostReadable := false
	if strings.TrimSpace(workDir) != "" {
		if st, serr := os.Stat(workDir); serr == nil && st.IsDir() {
			hostReadable = true
		}
	}
	cleanWorkDir := filepath.Clean(workDir)
	ts := time.Now().Format("20060102-150405")
	var out []domain.AcceptanceArtifact
	for idx, c := range candidates {
		if !c.valid || len(out) >= 8 {
			continue
		}
		relSlash := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(c.relPath), "\\", "/"), "./")
		if relSlash == "" {
			continue
		}
		baseName := sanitizeArtifactFileName(path.Base(relSlash))
		fname := fmt.Sprintf("%s-%s-%d-%s", requirementID, ts, idx+1, baseName)
		dstPath := filepath.Join(artifactDir, fname)
		var sizeBytes int64

		if hostReadable {
			srcPath := filepath.Clean(filepath.Join(cleanWorkDir, filepath.FromSlash(relSlash)))
			relCheck, relErr := filepath.Rel(cleanWorkDir, srcPath)
			if relErr != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
				continue
			}
			// 使用 Lstat 拒绝符号链接并确认是常规文件，避免产物链接指向工作目录之外的敏感文件后被复制并开放下载。
			info, statErr := os.Lstat(srcPath)
			if statErr != nil || !info.Mode().IsRegular() {
				if w.deps.Logger != nil {
					w.deps.Logger.WarnContext(ctx, "跳过非常规构建产物", "requirement_id", requirementID, "path", c.relPath, "error", statErr)
				}
				continue
			}
			if info.Size() <= 0 || info.Size() > maxDeliverableArtifactBytes {
				if w.deps.Logger != nil {
					w.deps.Logger.WarnContext(ctx, "跳过体积超限或为空的构建产物", "requirement_id", requirementID, "path", c.relPath, "size", info.Size())
				}
				continue
			}
			if err := copyFileForArtifact(srcPath, dstPath); err != nil {
				if w.deps.Logger != nil {
					w.deps.Logger.WarnContext(ctx, "复制构建产物失败", "requirement_id", requirementID, "path", c.relPath, "error", err)
				}
				continue
			}
			sizeBytes = info.Size()
		} else if sbx != nil && strings.TrimSpace(sbxID) != "" {
			if c.sizeBytes > maxDeliverableArtifactBytes {
				if w.deps.Logger != nil {
					w.deps.Logger.WarnContext(ctx, "跳过体积超限的容器构建产物", "requirement_id", requirementID, "path", c.relPath, "size", c.sizeBytes)
				}
				continue
			}
			raw, rerr := sbx.ReadFile(ctx, sbxID, relSlash)
			if rerr != nil || len(raw) == 0 || int64(len(raw)) > maxDeliverableArtifactBytes {
				if w.deps.Logger != nil {
					w.deps.Logger.WarnContext(ctx, "读取容器构建产物失败或体积非法", "requirement_id", requirementID, "path", c.relPath, "error", rerr)
				}
				continue
			}
			if werr := os.WriteFile(dstPath, raw, 0o644); werr != nil {
				if w.deps.Logger != nil {
					w.deps.Logger.WarnContext(ctx, "写入容器构建产物失败", "requirement_id", requirementID, "path", c.relPath, "error", werr)
				}
				continue
			}
			sizeBytes = int64(len(raw))
		} else {
			continue
		}

		mimeType := mime.TypeByExtension(strings.ToLower(filepath.Ext(baseName)))
		if mimeType == "" {
			mimeType = "application/octet-stream"
		}
		out = append(out, domain.AcceptanceArtifact{
			Kind:         "deliverable",
			Name:         fname,
			RouteOrLabel: strings.TrimSpace(c.relPath),
			MimeType:     mimeType,
			SizeBytes:    sizeBytes,
			StoragePath:  "/api/v1/artifacts/file/" + fname,
		})
	}
	return out, nil
}

// sanitizeArtifactFileName 将交付产物原始文件名清洗为仅含 ASCII 安全字符的文件名，避免路径穿越与 URL 编码歧义。
func sanitizeArtifactFileName(name string) string {
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), ".")
	if out == "" {
		return "artifact.bin"
	}
	ext := filepath.Ext(out)
	base := strings.TrimSuffix(out, ext)
	if len(base) > 80 {
		base = base[:80]
	}
	return base + ext
}

// copyFileForArtifact 将构建产物从工作区复制到持久化验收产物目录，失败时清理半成品文件。
func copyFileForArtifact(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	return out.Close()
}
