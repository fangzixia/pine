// 应用部署发布流水线（runDeploy）、静态托管同步与发布通知。
package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"pine/internal/agent"
	"pine/internal/deploy"
	"pine/internal/domain"
	"pine/internal/llm"
	"pine/internal/preview"
	"pine/internal/sandbox/docker"
	"pine/internal/storage"
)

func (w *Worker) runDeploy(ctx context.Context, job domain.Job) {
	logFn := func(kind, text string) {
		_, _ = w.deps.Repo.AppendJobLog(ctx, job.ID, kind, text)
	}
	depID, _ := job.Payload["deployment_id"].(string)
	reqID, _ := job.Payload["requirement_id"].(string)
	if reqID == "" {
		reqID = job.RequirementID
	}
	branchName, _ := job.Payload["branch_name"].(string)
	providerName, _ := job.Payload["provider"].(string)
	versionTag, _ := job.Payload["version_tag"].(string)
	envKind, _ := job.Payload["environment"].(string)
	targetURL, _ := job.Payload["target_url"].(string)
	rollbackOf, _ := job.Payload["rollback_of"].(string)

	failDeploy := func(reason string) {
		if w.isRunCanceled(ctx, job.OrganizationID, reqID, job.ID) {
			cleanCtx, cleanCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cleanCancel()
			_, _ = w.deps.Repo.AppendJobLog(cleanCtx, job.ID, "info", "部署任务已按用户请求停止")
			if depID != "" {
				_ = w.deps.Repo.UpdateDeploymentStatus(cleanCtx, depID, "failed", "", []domain.DeploymentStep{{Name: "已取消部署", Status: "failed"}}, 0)
			}
			_ = w.deps.Repo.UpdateJobState(cleanCtx, job.ID, "canceled", 100, "用户已停止部署任务")
			return
		}
		logFn("err", "发布失败: "+reason)
		if depID != "" {
			_ = w.deps.Repo.UpdateDeploymentStatus(ctx, depID, "failed", "", []domain.DeploymentStep{{Name: "执行部署", Status: "failed"}}, 0)
		}
		// 已通过验收的需求在部署阶段失败时，保持 accepted 状态（不回退到门禁失败），方便修正部署配置后直接重试发布。
		if reqID != "" {
			_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, reqID, domain.StatusAccepted, "", "")
		}
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, reason)
		if w.deps.Notifier != nil {
			w.deps.Notifier.Send(ctx, job.OrganizationID, domain.NotifyEventDeployFailed,
				"应用发布失败："+versionTag,
				"原因："+reason,
				"deployment", depID)
		}
	}

	projDet, err := w.deps.Repo.GetProjectDetail(ctx, job.OrganizationID, job.ProjectID)
	if err != nil {
		failDeploy("读取项目配置失败: " + err.Error())
		return
	}
	// 兜底拦截：仅 web 与 backend 允许部署，避免历史部署任务或旧会话续跑为 CLI/桌面端项目执行服务器部署。
	if profile, ok := domain.ProfileForProjectType(projDet.Project.ProjectType); !ok || !profile.SupportsHostedDeployment() {
		failDeploy("CLI 与桌面端项目不部署到服务器，请直接在验收台下载构建产物")
		return
	}

	start := time.Now()
	commitSHA := projDet.Project.LastCommitSHA

	// 若为一键版本回滚（rollback_of 非空），直接定位历史部署镜像标签并秒级重启容器，无需重新拉码构建。
	// 若为一键版本回滚（rollback_of 非空）：平台托管静态站走同一静态发布管道，交换当前版本与上一版本目录；
	// 容器/SSH 部署则定位历史镜像标签秒级重启容器。
	if rollbackOf != "" && isSafeStaticSlug(projDet.Project.Slug) {
		slug := projDet.Project.Slug
		// 与正式发布共用租户隔离目录：live/<orgID>/<slug>，避免多租户同名 slug 互相覆盖与串站。
		liveDir, dirOK := preview.HostedLiveDir(job.OrganizationID, slug)
		if dirOK {
			liveRoot := filepath.Dir(liveDir)
			backupDir := filepath.Join(liveRoot, "."+slug+"-previous")
			_, liveManifestErr := os.Stat(filepath.Join(liveDir, ".pine-release.json"))
			_, backupManifestErr := os.Stat(filepath.Join(backupDir, ".pine-release.json"))
			if liveManifestErr == nil && backupManifestErr == nil {
				targetTag := versionTag
				for _, prev := range projDet.Deployments {
					if prev.ID == rollbackOf && prev.VersionTag != "" {
						targetTag = prev.VersionTag
						if prev.CommitSHA != "" {
							commitSHA = prev.CommitSHA
						}
						break
					}
				}
				tmpDir := filepath.Join(liveRoot, "."+slug+"-rollback-"+job.ID[:min(8, len(job.ID))])
				_ = os.RemoveAll(tmpDir)
				if rerr := os.Rename(liveDir, tmpDir); rerr != nil {
					failDeploy("切换静态回滚目录失败: " + rerr.Error())
					return
				}
				if rerr := os.Rename(backupDir, liveDir); rerr != nil {
					_ = os.Rename(tmpDir, liveDir)
					failDeploy("恢复上一静态发布版本失败: " + rerr.Error())
					return
				}
				_ = os.Rename(tmpDir, backupDir)
				manifest := fmt.Sprintf(`{"version_tag":%q,"commit_sha":%q,"requirement_id":%q,"rollback_of":%q,"deployed_at":%q}`,
					targetTag, commitSHA, reqID, rollbackOf, time.Now().UTC().Format(time.RFC3339))
				if werr := os.WriteFile(filepath.Join(liveDir, ".pine-release.json"), []byte(manifest), 0o644); werr != nil {
					logFn("err", "写入回滚发布清单失败: "+werr.Error())
				}
				livePath := "/apps/" + slug + "/"
				logFn("ok", fmt.Sprintf("✓ 静态应用已回滚至上一发布版本 %s：%s", targetTag, livePath))
				if w.deps.Preview != nil {
					if rerr := w.deps.Preview.RegisterLiveDir(ctx, job.OrganizationID, preview.HostedAppKey(job.OrganizationID, slug), liveDir); rerr != nil {
						logFn("err", "✗ 持久化托管应用路由失败: "+rerr.Error())
					}
				}
				_ = w.deps.Repo.UpdateProjectEnvironmentURL(ctx, job.OrganizationID, job.ProjectID, envKind, livePath)
				durMS := time.Since(start).Milliseconds()
				if depID != "" {
					_ = w.deps.Repo.UpdateDeploymentStatus(ctx, depID, "active", "blue", []domain.DeploymentStep{
						{Name: "定位历史发布版本 " + targetTag, Status: "succeeded", DurationMS: max(50, durMS/2)},
						{Name: "切换静态发布目录 " + livePath, Status: "succeeded", DurationMS: max(50, durMS/2)},
					}, durMS)
				}
				if reqID != "" {
					_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, reqID, domain.StatusDeployed, commitSHA, "")
				}
				_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
				w.notifyDeploySucceeded(ctx, job.OrganizationID, depID, projDet.Project.Name, targetTag, "静态应用已一键回滚至 "+livePath)
				return
			}
		}
	}

	if rollbackOf != "" && w.deps.Deployers != nil {
		targetTag := versionTag
		for _, prev := range projDet.Deployments {
			if prev.ID == rollbackOf && prev.VersionTag != "" {
				targetTag = prev.VersionTag
				if prev.CommitSHA != "" {
					commitSHA = prev.CommitSHA
				}
				break
			}
		}
		logFn("cmd", fmt.Sprintf("执行一键历史版本回滚：直接切换容器至保留镜像标签 %s", targetTag))
		sshPort, _, _ := w.deps.Repo.GetProjectEnvVarRaw(ctx, job.OrganizationID, job.ProjectID, "DEPLOY_SSH_PORT")
		sshKey := w.resolveProjectSecretOrPlain(ctx, job.OrganizationID, job.ProjectID, "DEPLOY_SSH_KEY")
		deployer := w.deps.Deployers.Resolve(providerName)
		res, derr := deployer.Deploy(ctx, deploy.Request{
			OrganizationID: job.OrganizationID,
			DeploymentID:   depID,
			ProjectSlug:    projDet.Project.Slug,
			CommitSHA:      commitSHA,
			VersionTag:     targetTag,
			Environment:    envKind,
			TargetURL:      targetURL,
			AppPort:        8080,
			HealthPath:     "/api/health",
			SSHPort:        sshPort,
			SSHKey:         sshKey,
		})
		if derr != nil {
			failDeploy("历史镜像回滚失败: " + derr.Error())
			return
		}
		accessURL := w.persistDeployAccessURL(ctx, job.OrganizationID, job.ProjectID, projDet.Project.Slug, envKind, providerName, res.Endpoint)
		if accessURL != "" {
			logFn("ok", "✓ 项目访问地址："+accessURL)
		}
		logFn("ok", "✓ "+res.Message)
		if depID != "" {
			_ = w.deps.Repo.UpdateDeploymentStatus(ctx, depID, "active", res.Slot, []domain.DeploymentStep{
				{Name: "历史镜像回滚", Status: "succeeded", DurationMS: res.DurationMS},
			}, time.Since(start).Milliseconds())
		}
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
		if w.deps.Notifier != nil {
			w.deps.Notifier.Send(ctx, job.OrganizationID, domain.NotifyEventDeploySucceeded,
				"应用已一键回滚至 "+targetTag, res.Message, "deployment", depID)
		}
		return
	}

	deployDir, dirErr := storage.DeployDir(job.OrganizationID, job.ID)
	if dirErr != nil {
		failDeploy("解析发布工作目录失败: " + dirErr.Error())
		return
	}
	_ = os.RemoveAll(deployDir)

	// 1. 纯发布拉码：按已验收的不可变版本标签（Tag）或项目主分支拉取代码（代码合并与打标已在验收通过阶段完成）。
	gitToken := w.resolveProjectGitToken(ctx, job.OrganizationID, job.ProjectID)
	if w.deps.Git != nil && len(projDet.Project.Repositories) > 0 {
		defBranch := projDet.Project.DefaultBranch
		if defBranch == "" {
			defBranch = "main"
		}
		releaseRef := strings.TrimSpace(versionTag)
		if releaseRef == "" {
			releaseRef = defBranch
		}
		for _, repo := range projDet.Project.Repositories {
			mp := domain.NormalizeMountPath(repo.MountPath)
			if mp == "" {
				mp = domain.DeriveRepoMountPath(repo.RepoURL, repo.Name)
			}
			repoDest := filepath.Join(deployDir, filepath.FromSlash(mp))
			_ = os.MkdirAll(repoDest, 0o755)
			usedRef := releaseRef
			// 每次尝试独立计时，避免回退分支复用首次 clone 已耗尽的超时上下文。
			cloneAttempt := func(ref string) error {
				attemptCtx, attemptCancel := context.WithTimeout(ctx, 20*time.Second)
				defer attemptCancel()
				return w.deps.Git.Clone(attemptCtx, repo.RepoURL, ref, repoDest, gitToken)
			}
			cerr := cloneAttempt(releaseRef)
			if cerr != nil && releaseRef != defBranch {
				// 若该仓库未打该标签，回退拉取已合并的默认主分支（或需求分支兼容历史数据）。
				usedRef = defBranch
				cerr = cloneAttempt(defBranch)
			}
			if cerr != nil && branchName != "" && branchName != defBranch {
				usedRef = branchName
				cerr = cloneAttempt(branchName)
			}
			if cerr != nil {
				logFn("cmd", fmt.Sprintf("拉取发布源码 [%s/] 提示: %v", mp, cerr))
			} else {
				logFn("ok", fmt.Sprintf("✓ 已按发布基准拉取源码 [%s/] (%s)", mp, usedRef))
			}
		}
	}

	// 2. 若为纯静态 Web 应用（存在 index.html 且无自定义 Dockerfile）且部署到本平台托管，直接发布到持久化托管目录 /apps/{slug}/。
	// 同时检查根目录与各仓库 mount_path 子目录，避免多仓库/挂载子目录结构下漏判静态入口或 Dockerfile。
	staticRoot := findWorkspaceStaticPreviewDir(deployDir, projDet.Project.Repositories)
	dockerfileDir := findWorkspaceDockerfileDir(deployDir, projDet.Project.Repositories)
	hasDockerfile := dockerfileDir != ""
	isPlatformTarget := providerName == "" || providerName == "docker_local"
	if staticRoot != "" && !hasDockerfile && isPlatformTarget {
		slug := projDet.Project.Slug
		if !isSafeStaticSlug(slug) {
			failDeploy("项目标识（slug）不合法，拒绝发布静态产物")
			return
		}
		// 原子发布：先完整拷贝到暂存目录，再通过目录交换切换线上版本；中途失败时恢复上一版本，避免 RemoveAll 后拷贝失败导致线上版本丢失。
		// 发布目录按租户隔离：live/<orgID>/<slug>，杜绝跨租户同名 slug 互相覆盖与串站。
		liveDir, dirOK := preview.HostedLiveDir(job.OrganizationID, slug)
		if !dirOK {
			failDeploy("项目或组织标识不合法，拒绝发布静态产物")
			return
		}
		liveRoot := filepath.Dir(liveDir)
		if err := os.MkdirAll(liveRoot, 0o755); err != nil {
			failDeploy("创建静态托管根目录失败: " + err.Error())
			return
		}
		stagingDir := filepath.Join(liveRoot, "."+slug+"-staging-"+job.ID[:min(8, len(job.ID))])
		backupDir := filepath.Join(liveRoot, "."+slug+"-previous")
		_ = os.RemoveAll(stagingDir)
		if err := copyDirContents(staticRoot, stagingDir); err != nil {
			_ = os.RemoveAll(stagingDir)
			failDeploy("拷贝静态发布产物失败: " + err.Error())
			return
		}
		// 写入版本清单，便于验收版本与上线版本一致性核对。
		manifest := fmt.Sprintf(`{"version_tag":%q,"commit_sha":%q,"requirement_id":%q,"deployed_at":%q}`,
			versionTag, commitSHA, reqID, time.Now().UTC().Format(time.RFC3339))
		if werr := os.WriteFile(filepath.Join(stagingDir, ".pine-release.json"), []byte(manifest), 0o644); werr != nil {
			_ = os.RemoveAll(stagingDir)
			failDeploy("写入发布清单失败: " + werr.Error())
			return
		}
		_ = os.RemoveAll(backupDir)
		hadLive := false
		if _, statErr := os.Stat(liveDir); statErr == nil {
			if rerr := os.Rename(liveDir, backupDir); rerr != nil {
				_ = os.RemoveAll(stagingDir)
				failDeploy("切换静态发布目录失败: " + rerr.Error())
				return
			}
			hadLive = true
		}
		if rerr := os.Rename(stagingDir, liveDir); rerr != nil {
			if hadLive {
				_ = os.Rename(backupDir, liveDir)
			}
			_ = os.RemoveAll(stagingDir)
			failDeploy("启用静态发布产物失败: " + rerr.Error())
			return
		}
		// 保留上一版本目录（.<slug>-previous）作为一键回滚槽位；首次发布无上一版本时清理陈旧备份。
		if !hadLive {
			_ = os.RemoveAll(backupDir)
		}
		if w.deps.Preview != nil {
			if rerr := w.deps.Preview.RegisterLiveDir(ctx, job.OrganizationID, preview.HostedAppKey(job.OrganizationID, slug), liveDir); rerr != nil {
				logFn("err", "✗ 持久化托管应用路由失败: "+rerr.Error())
			}
		}
		durMS := time.Since(start).Milliseconds()
		livePath := "/apps/" + slug + "/"
		_ = w.deps.Repo.UpdateProjectEnvironmentURL(ctx, job.OrganizationID, job.ProjectID, envKind, livePath)
		logFn("ok", fmt.Sprintf("✓ 静态应用已发布至本平台托管：%s（版本 %s）", livePath, versionTag))
		if depID != "" {
			_ = w.deps.Repo.UpdateDeploymentStatus(ctx, depID, "active", "blue", []domain.DeploymentStep{
				{Name: "拉取合并分支", Status: "succeeded", DurationMS: max(50, durMS/3)},
				{Name: "发布静态产物", Status: "succeeded", DurationMS: max(50, durMS/3)},
				{Name: "挂载托管路由 " + livePath, Status: "succeeded", DurationMS: max(50, durMS/3)},
			}, durMS)
		}
		if reqID != "" {
			_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, reqID, domain.StatusDeployed, commitSHA, "")
		}
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
		w.notifyDeploySucceeded(ctx, job.OrganizationID, depID, projDet.Project.Name, versionTag, "静态应用已发布至 "+livePath)
		return
	}

	// 3. 容器 / 远程 SSH 真实部署：优先交由 AI 部署代理自主探测、协商端口、排错重试并完成健康验证。
	var sshKey, sshPort, sshHost, sshUser, deployNotes string
	if providerName == "docker_ssh" {
		if plainVal, secID, kerr := w.deps.Repo.GetProjectEnvVarRaw(ctx, job.OrganizationID, job.ProjectID, "DEPLOY_SSH_KEY"); kerr == nil {
			if secID != "" && w.deps.Cipher != nil {
				if ct, nonce, serr := w.deps.Repo.GetEncryptedSecret(ctx, job.OrganizationID, secID); serr == nil {
					if raw, derr := w.deps.Cipher.DecryptSecret(ct, nonce); derr == nil {
						sshKey = raw
					}
				}
			} else {
				sshKey = plainVal
			}
		}
		if pv, _, perr := w.deps.Repo.GetProjectEnvVarRaw(ctx, job.OrganizationID, job.ProjectID, "DEPLOY_SSH_PORT"); perr == nil {
			sshPort = strings.TrimSpace(pv)
		}
		if hv, _, herr := w.deps.Repo.GetProjectEnvVarRaw(ctx, job.OrganizationID, job.ProjectID, "DEPLOY_SSH_HOST"); herr == nil {
			sshHost = strings.TrimSpace(hv)
		}
		if uv, _, uerr := w.deps.Repo.GetProjectEnvVarRaw(ctx, job.OrganizationID, job.ProjectID, "DEPLOY_SSH_USER"); uerr == nil {
			sshUser = strings.TrimSpace(uv)
		}
		if sshHost == "" {
			sshHost = targetURL
		}
	}
	if notes, _, nerr := w.deps.Repo.GetProjectEnvVarRaw(ctx, job.OrganizationID, job.ProjectID, "DEPLOY_NOTES"); nerr == nil && strings.TrimSpace(notes) != "" {
		deployNotes = strings.TrimSpace(notes)
		logFn("info", "已加载项目部署说明（供 AI 自主部署参考）")
	}

	// 若部署到本平台容器（docker_local）且项目配置了平台托管存储（PG/Redis/MinIO），
	// 先确保项目级持久化托管服务与专属网络就绪，并将网络名与连接变量透传给容器部署与 AI 部署代理。
	var managedDeploySvc docker.ManagedServicesResult
	if isPlatformTarget && len(projDet.Resources) > 0 && w.deps.Sandbox != nil {
		if drv, derr := w.deps.Sandbox.Driver("docker"); derr == nil {
			if dockerDrv, ok := drv.(*docker.Driver); ok {
				if svcRes, serr := dockerDrv.EnsureProjectServices(ctx, job.OrganizationID, job.ProjectID, projDet.Resources, logFn); serr != nil {
					failDeploy("准备项目持久化托管存储失败: " + serr.Error())
					return
				} else {
					managedDeploySvc = svcRes
				}
			}
		}
	}
	if managedDeploySvc.NetworkName != "" {
		var hintLines []string
		hintLines = append(hintLines, fmt.Sprintf("平台持久化托管存储网络：%s（本地 docker run 请加入 --network %s）", managedDeploySvc.NetworkName, managedDeploySvc.NetworkName))
		for k, v := range managedDeploySvc.EnvVars {
			hintLines = append(hintLines, fmt.Sprintf("托管存储环境变量：%s=%s", k, v))
		}
		managedHint := strings.Join(hintLines, "\n")
		if deployNotes != "" {
			deployNotes += "\n\n" + managedHint
		} else {
			deployNotes = managedHint
		}
	}
	labelHint := fmt.Sprintf("平台受管容器归属标签（使用 docker run 启动服务容器时请附带）：--label pine.managed=true --label pine.deploy=true --label pine.organization_id=%s --label pine.project_slug=%s",
		strings.TrimSpace(job.OrganizationID), strings.TrimSpace(projDet.Project.Slug))
	if deployNotes != "" {
		deployNotes += "\n\n" + labelHint
	} else {
		deployNotes = labelHint
	}

	engineCfg := w.resolveSystemEngine(ctx, job.OrganizationID, projDet.Project)
	llmReq := w.resolveLLMRequestForEngine(ctx, job.OrganizationID, projDet.Project, engineCfg, "standard")
	if w.deps.Gateway != nil && llmReq.ProviderType != "mock" {
		scopeID := depID
		if scopeID == "" {
			scopeID = job.ID
		}
		depSess, resumeMsgs := w.loadOrCreateAgentSession(ctx, job.OrganizationID, job.ProjectID, "deployment", scopeID, "deploy", "", job.ID)
		runCtx, unregisterCtrl := w.controls.Register(ctx, depSess.ID)
		defer unregisterCtrl()
		runCtx = llm.WithUsageScope(runCtx, llm.UsageScope{
			OrganizationID: job.OrganizationID,
			ProjectID:      job.ProjectID,
			RequirementID:  reqID,
			JobID:          job.ID,
			Phase:          "deploy",
		})

		instruction, _ := job.Payload["instruction"].(string)

		baseDepIn := depSess.TotalInputTokens
		baseDepOut := depSess.TotalOutputTokens
		var depSessMu sync.Mutex
		var deployCompactLLM *llm.ChatRequest
		if stdLLM := w.resolveLLMRequestForEngine(ctx, job.OrganizationID, projDet.Project, engineCfg, "standard"); stdLLM.ProviderType != "" && stdLLM.ProviderType != "mock" {
			deployCompactLLM = &stdLLM
		}
		deployMemIndex := agent.BuildMemoryIndex(ctx, w.deps.Repo, job.OrganizationID, job.ProjectID, "deploy")
		deployAgent := agent.NewDeployAgent(w.deps.Gateway)
		aiRes, aiErr := deployAgent.Execute(runCtx, agent.DeployAgentRequest{
			ProjectName:    projDet.Project.Name,
			ProjectSlug:    projDet.Project.Slug,
			VersionTag:     versionTag,
			Provider:       providerName,
			WorkDir:        deployDir,
			Repositories:   projDet.Project.Repositories,
			DeployNotes:    deployNotes,
			SSHHost:        sshHost,
			SSHPort:        sshPort,
			SSHUser:        sshUser,
			SSHKey:         sshKey,
			Instruction:    instruction,
			PromptCacheKey: "pine:deploy:" + depSess.ID,
			ResumeMessages: resumeMsgs,
			LastActivityAt: depSess.UpdatedAt,
			OrganizationID: job.OrganizationID,
			ProjectID:      job.ProjectID,
			MemoryIndex:    deployMemIndex,
			MemoryStore:    w.deps.Repo,
			SteerProvider: func() []string {
				return w.controls.DrainSteers(depSess.ID)
			},
			OnTodosUpdate: func(todos []domain.AgentTodo) {
				depSessMu.Lock()
				depSess.Todos = todos
				snap := depSess
				depSessMu.Unlock()
				_, _ = w.deps.Repo.UpsertAgentSession(ctx, snap)
			},
			OnTurnComplete: func(_ int, _ int, msgs []llm.Message, totalIn, totalOut, lastIn int64) {
				depSessMu.Lock()
				if raw, merr := json.Marshal(msgs); merr == nil {
					depSess.MessagesJSON = raw
				}
				depSess.TotalInputTokens = baseDepIn + totalIn
				depSess.TotalOutputTokens = baseDepOut + totalOut
				depSess.LastInputTokens = lastIn
				snap := depSess
				depSessMu.Unlock()
				_, _ = w.deps.Repo.UpsertAgentSession(ctx, snap)
			},
			LLMRequest:           llmReq,
			CompactionLLMRequest: deployCompactLLM,
			OnEvent: func(ev agent.Event) {
				_, _ = w.deps.Repo.AppendJobLogWithMeta(ctx, job.ID, ev.Kind, ev.Text, eventToLogMeta(depSess.ID, ev))
			},
		})

		// 部署 Agent 的 Token 用量已由网关观察者按调用逐条计入 ai_usage_events，无需在此重复记录。

		if aiRes != nil {
			depSessMu.Lock()
			if raw, merr := json.Marshal(aiRes.Messages); merr == nil {
				depSess.MessagesJSON = raw
			}
			depSess.TotalInputTokens = baseDepIn + aiRes.TokenInput
			depSess.TotalOutputTokens = baseDepOut + aiRes.TokenOutput
			depSess.LastInputTokens = aiRes.LastInputTokens
			if aiRes.CompactedSummary != "" {
				depSess.SummaryMarkdown = aiRes.CompactedSummary
			} else if aiRes.Summary != "" {
				depSess.SummaryMarkdown = aiRes.Summary
			}
			depSessMu.Unlock()
		}

		// 若部署代理因高风险确认/缺少配置主动挂起，保存 Session 检查点等待人工回复续跑。
		if aiErr == nil && aiRes != nil && aiRes.StopReason == "suspended" {
			inter, planMD := buildInteractionFromSuspend(aiRes.SuspendKind, aiRes.SuspendData)
			depSess.PendingInteraction = inter
			if planMD != "" {
				depSess.PlanMarkdown = planMD
			}
			if aiRes.SuspendKind == "approval" {
				depSess.Status = "waiting_approval"
			} else {
				depSess.Status = "waiting_answer"
			}
			_, _ = w.deps.Repo.UpsertAgentSession(ctx, depSess)
			_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
			return
		}

		if aiErr != nil || aiRes == nil || !aiRes.Success {
			canceled := (aiRes != nil && aiRes.StopReason == "canceled") || w.isRunCanceled(ctx, job.OrganizationID, reqID, job.ID)
			cleanCtx, cleanCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cleanCancel()
			if canceled {
				depSess.Status = "stopped"
				depSess.PendingInteraction = nil
				_, _ = w.deps.Repo.UpsertAgentSession(cleanCtx, depSess)
				failDeploy("用户已停止部署任务")
				return
			}
			depSess.Status = "failed"
			_, _ = w.deps.Repo.UpsertAgentSession(cleanCtx, depSess)
			reason := ""
			if aiRes != nil && aiRes.FailureReason != "" {
				reason = aiRes.FailureReason
			} else if aiErr != nil {
				reason = aiErr.Error()
			} else {
				reason = "AI 自主部署未通过健康验证"
			}
			failDeploy(reason)
			return
		}
		depSess.Status = "completed"
		depSess.PendingInteraction = nil
		_, _ = w.deps.Repo.UpsertAgentSession(ctx, depSess)
		accessURL := w.persistDeployAccessURL(ctx, job.OrganizationID, job.ProjectID, projDet.Project.Slug, envKind, providerName, aiRes.AccessURL)
		if accessURL != "" {
			logFn("ok", "✓ 项目访问地址："+accessURL)
		} else if aiRes.AccessURL != "" {
			logFn("ok", "✓ 访问地址："+aiRes.AccessURL)
		}
		if depID != "" {
			_ = w.deps.Repo.UpdateDeploymentStatus(ctx, depID, "active", "", []domain.DeploymentStep{
				{Name: "拉取合并分支", Status: "succeeded", DurationMS: 300},
				{Name: fmt.Sprintf("AI 自主部署与排错（%d 轮 · %d 次操作）", aiRes.Rounds, aiRes.ToolCalls), Status: "succeeded", DurationMS: max(100, aiRes.DurationMS-300)},
				{Name: "健康探测验证通过", Status: "succeeded", DurationMS: 200},
			}, aiRes.DurationMS)
		}
		if reqID != "" {
			_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, reqID, domain.StatusDeployed, commitSHA, "")
		}
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
		w.notifyDeploySucceeded(ctx, job.OrganizationID, depID, projDet.Project.Name, versionTag, firstNonEmptyStr(accessURL, aiRes.AccessURL, "应用已通过 AI 自主部署并完成健康验证"))
		return
	}

	// 无真实大模型配置时的确定性回退适配器。
	logFn("cmd", fmt.Sprintf("调度 %s 部署适配器执行版本 %s 发布", providerName, versionTag))
	prov := w.deps.Deployers.Resolve(providerName)
	primaryRepoURL := ""
	if pr, ok := projDet.Project.PrimaryRepository(); ok {
		primaryRepoURL = pr.RepoURL
	}
	deployContextDir := deployDir
	if dockerfileDir != "" {
		deployContextDir = dockerfileDir
	}
	res, err := prov.Deploy(ctx, deploy.Request{
		OrganizationID: job.OrganizationID,
		DeploymentID:   depID,
		ProjectSlug:    projDet.Project.Slug,
		RepoURL:        primaryRepoURL,
		CommitSHA:      commitSHA,
		VersionTag:     versionTag,
		Environment:    envKind,
		TargetURL:      targetURL,
		ContextDir:     deployContextDir,
		AppPort:        8080,
		HealthPath:     "/api/health",
		BuildCmd:       projDet.Project.BuildCmd,
		Network:        managedDeploySvc.NetworkName,
		EnvVars:        managedDeploySvc.EnvVars,
		SSHPort:        sshPort,
		SSHKey:         sshKey,
	})
	if err != nil {
		failDeploy(err.Error())
		return
	}
	accessURL := w.persistDeployAccessURL(ctx, job.OrganizationID, job.ProjectID, projDet.Project.Slug, envKind, providerName, res.Endpoint)
	if accessURL != "" {
		logFn("ok", "✓ 项目访问地址："+accessURL)
	}
	logFn("ok", res.Message)
	if depID != "" {
		_ = w.deps.Repo.UpdateDeploymentStatus(ctx, depID, res.Status, res.Slot, []domain.DeploymentStep{
			{Name: "拉取合并分支", Status: "succeeded", DurationMS: 300},
			{Name: "构建发布产物", Status: "succeeded", DurationMS: max(100, res.DurationMS/2)},
			{Name: "健康检查与切流", Status: "succeeded", DurationMS: max(50, res.DurationMS/2)},
		}, res.DurationMS)
	}
	if reqID != "" {
		_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, reqID, domain.StatusDeployed, commitSHA, "")
	}
	_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
	w.notifyDeploySucceeded(ctx, job.OrganizationID, depID, projDet.Project.Name, versionTag, res.Message)
}

// persistDeployAccessURL 将部署产出的真实访问地址注册到平台托管反代并持久化至项目环境表，
// 本机容器/回环地址自动挂载为 /apps/<slug>/ 供浏览器统一访问，外部服务器地址则直接保留。
func (w *Worker) persistDeployAccessURL(ctx context.Context, orgID, projectID, slug, envKind, providerName, rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	isPlatform := providerName == "" || providerName == "docker_local"
	proxyRegistered := false
	if rawURL != "" && w.deps.Preview != nil && isSafeStaticSlug(slug) && isPlatform &&
		(strings.HasPrefix(strings.ToLower(rawURL), "http://") || strings.HasPrefix(strings.ToLower(rawURL), "https://")) {
		if rerr := w.deps.Preview.Register(ctx, orgID, preview.HostedAppKey(orgID, slug), rawURL); rerr == nil {
			proxyRegistered = true
		}
	}

	persisted := rawURL
	if proxyRegistered && isLoopbackURL(rawURL) {
		persisted = "/apps/" + slug + "/"
	} else if persisted == "" && isPlatform && isSafeStaticSlug(slug) {
		persisted = "/apps/" + slug + "/"
	}
	if persisted != "" && w.deps.Repo != nil {
		_ = w.deps.Repo.UpdateProjectEnvironmentURL(ctx, orgID, projectID, envKind, persisted)
	}
	return persisted
}

func isLoopbackURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	h := strings.ToLower(strings.TrimSpace(u.Hostname()))
	return h == "127.0.0.1" || h == "localhost" || h == "::1" || h == "0.0.0.0"
}

// notifyDeploySucceeded 在任意部署路径（静态托管 / AI 部署 / 适配器部署 / 回滚）成功后统一发送发布成功通知。
func (w *Worker) notifyDeploySucceeded(ctx context.Context, orgID, depID, projectName, versionTag, detail string) {
	if w.deps.Notifier == nil {
		return
	}
	title := "应用已发布上线"
	if strings.TrimSpace(versionTag) != "" {
		title = "应用已发布上线：" + versionTag
	}
	body := strings.TrimSpace(fmt.Sprintf("项目「%s」%s", projectName, detail))
	w.deps.Notifier.Send(ctx, orgID, domain.NotifyEventDeploySucceeded, title, body, "deployment", depID)
}

// isSafeStaticSlug 校验托管静态发布目录名，避免路径穿越。
func isSafeStaticSlug(slug string) bool {
	if len(slug) < 2 || len(slug) > 41 {
		return false
	}
	for i, ch := range slug {
		if ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || (ch == '-' && i > 0) {
			continue
		}
		return false
	}
	return true
}

func firstNonEmptyStr(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func copyDirContents(src, dst string) error {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() == ".git" {
			continue
		}
		srcPath := filepath.Join(src, entry.Name())
		dstPath := filepath.Join(dst, entry.Name())
		if entry.IsDir() {
			if err := copyDirContents(srcPath, dstPath); err != nil {
				return err
			}
			continue
		}
		data, err := os.ReadFile(srcPath)
		if err != nil {
			return err
		}
		if err := os.WriteFile(dstPath, data, 0o644); err != nil {
			return err
		}
	}
	return nil
}
