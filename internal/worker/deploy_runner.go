// 应用部署发布流水线（runDeploy）、静态托管同步与发布通知。
package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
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
	"pine/internal/store"
	"pine/internal/timeutil"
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
					targetTag, commitSHA, reqID, rollbackOf, timeutil.Now().Format(time.RFC3339))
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
	// 部署任务结束后无论成功、失败或取消，一律清理本次拉取的临时源码目录，不在磁盘残留垃圾。
	defer func() { _ = os.RemoveAll(deployDir) }()

	// 1. 纯发布拉码：按已验收的不可变版本标签（Tag）或项目主分支拉取代码（代码合并与打标已在验收通过阶段完成）。
	gitToken := w.resolveProjectGitToken(ctx, job.OrganizationID, job.ProjectID)
	if w.deps.Git != nil && (projDet.Project.IsManaged() || len(projDet.Project.Repositories) > 0) {
		defBranch := projDet.Project.DefaultBranch
		if defBranch == "" {
			defBranch = "main"
		}
		releaseRef := strings.TrimSpace(versionTag)
		if releaseRef == "" {
			releaseRef = defBranch
		}
		type deployRepoSource struct {
			mountPath string
			targetURL string
			token     string
		}
		var sources []deployRepoSource
		if projDet.Project.IsManaged() {
			repoDir, rerr := storage.ResolveManagedRepoDir(projDet.Project.OrganizationID, projDet.Project.Slug)
			if rerr != nil {
				failDeploy(rerr.Error())
				return
			}
			sources = append(sources, deployRepoSource{
				mountPath: managedRepoMountPath(projDet.Project),
				targetURL: repoDir,
			})
		} else {
			for _, repo := range projDet.Project.Repositories {
				mp := domain.NormalizeMountPath(repo.MountPath)
				if mp == "" {
					mp = domain.DeriveRepoMountPath(repo.RepoURL, repo.Name)
				}
				sources = append(sources, deployRepoSource{
					mountPath: mp,
					targetURL: repo.RepoURL,
					token:     gitToken,
				})
			}
		}
		for _, src := range sources {
			repoDest := filepath.Join(deployDir, filepath.FromSlash(src.mountPath))
			_ = os.MkdirAll(repoDest, 0o755)
			usedRef := releaseRef
			// 每次尝试独立计时，避免回退分支复用首次 clone 已耗尽的超时上下文。
			cloneAttempt := func(ref string) error {
				attemptCtx, attemptCancel := context.WithTimeout(ctx, 20*time.Second)
				defer attemptCancel()
				return w.deps.Git.Clone(attemptCtx, src.targetURL, ref, repoDest, src.token)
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
				logFn("cmd", fmt.Sprintf("拉取发布源码 [%s/] 提示: %v", src.mountPath, cerr))
			} else {
				logFn("ok", fmt.Sprintf("✓ 已按发布基准拉取源码 [%s/] (%s)", src.mountPath, usedRef))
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
			versionTag, commitSHA, reqID, timeutil.Now().Format(time.RFC3339))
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

	// 3. 容器 / 远程 SSH 真实部署：优先复用项目已验证的部署脚本（0 Token 确定性快路径）；
	// 首次无脚本、脚本失败或带人工追改指令时，自动交由部署代理探索/排错并固化更新脚本。
	if strings.TrimSpace(providerName) == "" {
		providerName = "docker_local"
	}
	if strings.TrimSpace(envKind) == "" {
		envKind = "production"
	}
	deployTargetID := resolveActiveDeployTargetID(projDet, depID)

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
		logFn("info", "已加载项目部署说明")
	}

	// 若部署到本平台容器（docker_local）且项目配置了平台托管存储（PG/Redis/MinIO），
	// 先确保项目级持久化托管服务与专属网络就绪，并将网络名与连接变量注入运行时环境。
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

	runtimeEnvVars, redactSecrets := w.collectDeployRuntimeEnv(ctx, job.OrganizationID, projDet.EnvVars, managedDeploySvc.EnvVars)
	if strings.TrimSpace(sshKey) != "" {
		redactSecrets = append(redactSecrets, sshKey)
	}
	if managedDeploySvc.NetworkName != "" {
		var hintLines []string
		hintLines = append(hintLines, fmt.Sprintf("平台持久化托管存储网络：%s（已通过 PINE_NETWORK 注入）", managedDeploySvc.NetworkName))
		for k := range managedDeploySvc.EnvVars {
			hintLines = append(hintLines, fmt.Sprintf("已注入托管存储环境变量：%s", k))
		}
		managedHint := strings.Join(hintLines, "\n")
		if deployNotes != "" {
			deployNotes += "\n\n" + managedHint
		} else {
			deployNotes = managedHint
		}
	}

	cleanupAfterDeploy := func(sshRunner *deploy.SSHRunner) {
		cleanOut := deploy.CleanupStaleDeployResources(ctx, deploy.ScriptRunRequest{
			OrganizationID: job.OrganizationID,
			ProjectSlug:    projDet.Project.Slug,
			Environment:    envKind,
			Provider:       providerName,
			VersionTag:     versionTag,
			SSHRunner:      sshRunner,
		}, deploy.DefaultKeepImages)
		if cleanOut != "" {
			logFn("info", "已自动清理旧版本容器与陈旧镜像："+strings.ReplaceAll(cleanOut, "\n", " | "))
		}
	}

	instruction, _ := job.Payload["instruction"].(string)
	scopeID := depID
	if scopeID == "" {
		scopeID = job.ID
	}
	var existingSession *domain.AgentSession
	if sess, serr := w.deps.Repo.GetAgentSessionByScope(ctx, job.OrganizationID, "deployment", scopeID); serr == nil && sess.ID != "" {
		existingSession = &sess
	}
	isResume := existingSession != nil && len(existingSession.MessagesJSON) > 2

	// 3.1 确定性快路径：存在已验证的项目部署脚本且非挂起续跑/追改时，直接执行脚本（0 Token），失败自动回落给 AI 自愈。
	var previousScriptErr string
	if deployTargetID != "" && !isResume && strings.TrimSpace(instruction) == "" {
		if savedScript, gerr := w.deps.Repo.GetProjectDeployScript(ctx, job.OrganizationID, job.ProjectID, deployTargetID, providerName); gerr == nil && savedScript != nil && strings.TrimSpace(savedScript.Script) != "" {
			logFn("cmd", fmt.Sprintf("命中项目已沉淀部署脚本（最近验证：%s），正在执行确定性发布...", firstNonEmptyStr(savedScript.LastVersionTag, "已保存")))
			var fastSSH *deploy.SSHRunner
			var sshInitErr error
			if providerName == "docker_ssh" {
				fastSSH, sshInitErr = deploy.NewSSHRunner(sshHost, sshPort, sshUser, sshKey)
				if fastSSH != nil {
					defer fastSSH.Close()
				}
			}
			if sshInitErr != nil {
				previousScriptErr = "初始化 SSH 连接失败: " + sshInitErr.Error()
				logFn("info", previousScriptErr+"，将转交部署代理处理")
			} else {
				scriptRes, serr := deploy.RunDeployScript(ctx, deploy.ScriptRunRequest{
					OrganizationID: job.OrganizationID,
					ProjectName:    projDet.Project.Name,
					ProjectSlug:    projDet.Project.Slug,
					Environment:    envKind,
					Provider:       providerName,
					VersionTag:     versionTag,
					WorkDir:        deployDir,
					Network:        managedDeploySvc.NetworkName,
					EnvVars:        runtimeEnvVars,
					RedactSecrets:  redactSecrets,
					SSHRunner:      fastSSH,
					Script:         savedScript.Script,
					Timeout:        5 * time.Minute,
				})
				if scriptRes != nil && strings.TrimSpace(scriptRes.Output) != "" {
					logFn("info", scriptRes.Output)
				}
				if serr != nil {
					previousScriptErr = serr.Error()
					if scriptRes != nil && scriptRes.Output != "" {
						previousScriptErr += "\n" + scriptRes.Output
					}
					logFn("info", "已沉淀部署脚本执行失败，自动转交 AI 部署代理排错并更新脚本...")
				} else {
					rawAccessURL := scriptRes.AccessURL
					if rawAccessURL == "" && providerName == "docker_ssh" && sshHost != "" && scriptRes.HostPort > 0 {
						rawAccessURL = fmt.Sprintf("http://%s:%d", fastSSH.HostOnly(), scriptRes.HostPort)
					}
					healthy := true
					var healthErr error
					if isPlatformTarget {
						if resolved, ok := w.ResolveHostedAppEndpoint(ctx, job.OrganizationID, projDet.Project.Slug, rawAccessURL); ok {
							if herr := waitDeployEndpointReady(ctx, resolved, 15*time.Second); herr != nil {
								healthy = false
								healthErr = herr
							} else if rawAccessURL == "" {
								rawAccessURL = resolved
							}
						} else {
							healthy = false
							healthErr = fmt.Errorf("未检测到运行中的受管部署容器（请确认脚本使用 $PINE_CONTAINER_NAME 与 $PINE_DOCKER_LABELS 启动服务）")
						}
					} else if rawAccessURL != "" {
						if herr := waitDeployEndpointReady(ctx, rawAccessURL, 15*time.Second); herr != nil {
							healthy = false
							healthErr = herr
						}
					}

					if !healthy {
						previousScriptErr = "部署脚本已退出 0，但服务可达性探测失败：" + healthErr.Error()
						logFn("info", previousScriptErr+"，自动转交 AI 部署代理排错并更新脚本...")
					} else {
						now := time.Now()
						savedScript.LastVerifiedAt = &now
						savedScript.LastVersionTag = versionTag
						_, _ = w.deps.Repo.UpsertProjectDeployScript(ctx, *savedScript)
						cleanupAfterDeploy(fastSSH)

						accessURL := w.persistDeployAccessURL(ctx, job.OrganizationID, job.ProjectID, projDet.Project.Slug, envKind, providerName, rawAccessURL)
						if accessURL != "" {
							logFn("ok", "✓ 项目访问地址："+accessURL)
						}
						durMS := time.Since(start).Milliseconds()
						logFn("ok", fmt.Sprintf("✓ 已通过项目部署脚本完成确定性发布（%s，耗时 %dms）", versionTag, durMS))
						if depID != "" {
							_ = w.deps.Repo.UpdateDeploymentStatus(ctx, depID, "active", "", []domain.DeploymentStep{
								{Name: "拉取发布源码", Status: "succeeded", DurationMS: 300},
								{Name: "复用项目部署脚本发布", Status: "succeeded", DurationMS: max(100, scriptRes.DurationMS)},
								{Name: "健康探测与资源清理", Status: "succeeded", DurationMS: 200},
							}, durMS)
						}
						if reqID != "" {
							_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, reqID, domain.StatusDeployed, commitSHA, "")
						}
						_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
						w.notifyDeploySucceeded(ctx, job.OrganizationID, depID, projDet.Project.Name, versionTag, firstNonEmptyStr(accessURL, rawAccessURL, "应用已通过项目部署脚本完成快速发布"))
						return
					}
				}
			}
		}
	}

	// 3.2 AI 探索 / 自愈路径：首次部署无脚本、快路径失败或人工续跑时，交由部署代理编写/修复脚本并实测固化。
	engineCfg := w.resolveSystemEngine(ctx, job.OrganizationID, projDet.Project)
	llmReq := w.resolveLLMRequestForEngine(ctx, job.OrganizationID, projDet.Project, engineCfg, "standard")
	if w.deps.Gateway != nil && llmReq.ProviderType != "mock" {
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

		baseDepIn := depSess.TotalInputTokens
		baseDepOut := depSess.TotalOutputTokens
		var depSessMu sync.Mutex
		var deployCompactLLM *llm.ChatRequest
		if stdLLM := w.resolveLLMRequestForEngine(ctx, job.OrganizationID, projDet.Project, engineCfg, "standard"); stdLLM.ProviderType != "" && stdLLM.ProviderType != "mock" {
			deployCompactLLM = &stdLLM
		}
		deployAgent := agent.NewDeployAgent(w.deps.Gateway)
		aiRes, aiErr := deployAgent.Execute(runCtx, agent.DeployAgentRequest{
			OrganizationID:      job.OrganizationID,
			ProjectID:           job.ProjectID,
			ProjectName:         projDet.Project.Name,
			ProjectSlug:         projDet.Project.Slug,
			Environment:         envKind,
			DeployTargetID:      deployTargetID,
			VersionTag:          versionTag,
			Provider:            providerName,
			WorkDir:             deployDir,
			Repositories:        projDet.Project.Repositories,
			Network:             managedDeploySvc.NetworkName,
			EnvVars:             runtimeEnvVars,
			RedactSecrets:       redactSecrets,
			DeployNotes:         deployNotes,
			PreviousScriptError: previousScriptErr,
			SSHHost:             sshHost,
			SSHPort:             sshPort,
			SSHUser:             sshUser,
			SSHKey:              sshKey,
			Instruction:         instruction,
			PromptCacheKey:      "pine:deploy:" + depSess.ID,
			ResumeMessages:      resumeMsgs,
			LastActivityAt:      depSess.UpdatedAt,
			DeployScriptStore:   w.deps.Repo,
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

		var cleanSSH *deploy.SSHRunner
		if providerName == "docker_ssh" {
			if r, err := deploy.NewSSHRunner(sshHost, sshPort, sshUser, sshKey); err == nil {
				cleanSSH = r
				defer cleanSSH.Close()
			}
		}
		cleanupAfterDeploy(cleanSSH)

		accessURL := w.persistDeployAccessURL(ctx, job.OrganizationID, job.ProjectID, projDet.Project.Slug, envKind, providerName, aiRes.AccessURL)
		if accessURL != "" {
			logFn("ok", "✓ 项目访问地址："+accessURL)
		} else if aiRes.AccessURL != "" {
			logFn("ok", "✓ 访问地址："+aiRes.AccessURL)
		}
		if depID != "" {
			_ = w.deps.Repo.UpdateDeploymentStatus(ctx, depID, "active", "", []domain.DeploymentStep{
				{Name: "拉取发布源码", Status: "succeeded", DurationMS: 300},
				{Name: fmt.Sprintf("AI 编写与验证部署脚本（%d 轮 · %d 次操作）", aiRes.Rounds, aiRes.ToolCalls), Status: "succeeded", DurationMS: max(100, aiRes.DurationMS-300)},
				{Name: "健康探测与资源清理", Status: "succeeded", DurationMS: 200},
			}, aiRes.DurationMS)
		}
		if reqID != "" {
			_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, reqID, domain.StatusDeployed, commitSHA, "")
		}
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
		w.notifyDeploySucceeded(ctx, job.OrganizationID, depID, projDet.Project.Name, versionTag, firstNonEmptyStr(accessURL, aiRes.AccessURL, "应用已通过 AI 脚本化部署并完成健康验证"))
		return
	}

	// 无真实大模型配置时的确定性回退适配器。
	logFn("cmd", fmt.Sprintf("调度 %s 部署适配器执行版本 %s 发布", providerName, versionTag))
	prov := w.deps.Deployers.Resolve(providerName)
	primaryRepoURL := ""
	if projDet.Project.IsManaged() {
		if repoDir, rerr := storage.RepositoryDir(projDet.Project.OrganizationID, projDet.Project.Slug); rerr == nil {
			primaryRepoURL = repoDir
		}
	} else if pr, ok := projDet.Project.PrimaryRepository(); ok {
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
		EnvVars:        runtimeEnvVars,
		SSHPort:        sshPort,
		SSHKey:         sshKey,
	})
	if err != nil {
		failDeploy(err.Error())
		return
	}
	cleanupAfterDeploy(nil)
	accessURL := w.persistDeployAccessURL(ctx, job.OrganizationID, job.ProjectID, projDet.Project.Slug, envKind, providerName, res.Endpoint)
	if accessURL != "" {
		logFn("ok", "✓ 项目访问地址："+accessURL)
	}
	logFn("ok", res.Message)
	if depID != "" {
		_ = w.deps.Repo.UpdateDeploymentStatus(ctx, depID, res.Status, res.Slot, []domain.DeploymentStep{
			{Name: "拉取发布源码", Status: "succeeded", DurationMS: 300},
			{Name: "构建发布产物", Status: "succeeded", DurationMS: max(100, res.DurationMS/2)},
			{Name: "健康检查与资源清理", Status: "succeeded", DurationMS: max(50, res.DurationMS/2)},
		}, res.DurationMS)
	}
	if reqID != "" {
		_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, reqID, domain.StatusDeployed, commitSHA, "")
	}
	_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
	w.notifyDeploySucceeded(ctx, job.OrganizationID, depID, projDet.Project.Name, versionTag, res.Message)
}

func resolveActiveDeployTargetID(projDet *store.ProjectDetail, depID string) string {
	if projDet == nil {
		return ""
	}
	if depID != "" {
		for _, d := range projDet.Deployments {
			if d.ID == depID && strings.TrimSpace(d.DeployTargetID) != "" {
				return strings.TrimSpace(d.DeployTargetID)
			}
		}
	}
	for _, t := range projDet.DeployTargets {
		if t.IsActive && strings.TrimSpace(t.ID) != "" {
			return strings.TrimSpace(t.ID)
		}
	}
	if len(projDet.DeployTargets) > 0 {
		return strings.TrimSpace(projDet.DeployTargets[0].ID)
	}
	return ""
}

// collectDeployRuntimeEnv 汇聚部署脚本运行所需的应用环境变量（排除控制面 SSH/说明保留键），
// 密文字段在内存中解密后仅注入执行进程并收集为日志脱敏集合，不写入脚本文本。
func (w *Worker) collectDeployRuntimeEnv(ctx context.Context, orgID string, projectVars []domain.ProjectEnvVar, managedVars map[string]string) (map[string]string, []string) {
	out := make(map[string]string, len(projectVars)+len(managedVars))
	var secrets []string
	for _, ev := range projectVars {
		key := strings.TrimSpace(ev.Key)
		if key == "" || strings.HasPrefix(key, "DEPLOY_SSH_") || key == "DEPLOY_NOTES" || strings.HasPrefix(key, "PINE_") {
			continue
		}
		val := ev.Value
		if ev.IsSecret && ev.SecretID != "" && w.deps.Cipher != nil {
			if ct, nonce, err := w.deps.Repo.GetEncryptedSecret(ctx, orgID, ev.SecretID); err == nil {
				if raw, derr := w.deps.Cipher.DecryptSecret(ct, nonce); derr == nil {
					val = raw
				}
			}
		}
		out[key] = val
		if ev.IsSecret && len(strings.TrimSpace(val)) >= 6 {
			secrets = append(secrets, val)
		}
	}
	for k, v := range managedVars {
		key := strings.TrimSpace(k)
		if key == "" || strings.HasPrefix(key, "PINE_") {
			continue
		}
		out[key] = v
		if len(strings.TrimSpace(v)) >= 6 && (strings.Contains(strings.ToUpper(key), "PASS") || strings.Contains(strings.ToUpper(key), "SECRET") || strings.Contains(v, "://")) {
			secrets = append(secrets, v)
		}
	}
	return out, secrets
}

// waitDeployEndpointReady 在超时窗口内轮询目标服务 HTTP/TCP 可达性（不假设特定健康检查路径），
// 用于确定性快路径发布后确认新实例已真实监听对外响应。
func waitDeployEndpointReady(ctx context.Context, rawURL string, timeout time.Duration) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return fmt.Errorf("无效的服务地址: %s", rawURL)
	}
	host := u.Host
	if _, _, splitErr := net.SplitHostPort(host); splitErr != nil {
		port := "80"
		if strings.EqualFold(u.Scheme, "https") {
			port = "443"
		}
		host = net.JoinHostPort(strings.Trim(host, "[]"), port)
	}
	deadline := time.Now().Add(timeout)
	httpClient := &http.Client{Timeout: 2 * time.Second}
	var lastErr error
	for time.Now().Before(deadline) {
		var dialer net.Dialer
		dctx, dcancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		conn, derr := dialer.DialContext(dctx, "tcp", host)
		dcancel()
		if derr == nil {
			_ = conn.Close()
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
			resp, herr := httpClient.Do(req)
			if herr == nil {
				_ = resp.Body.Close()
				return nil
			}
			// TCP 端口已建立连接但非 HTTP 或刚启动，也短暂重试一次；若仅 TCP 监听则直接视作可达。
			lastErr = herr
		} else {
			lastErr = derr
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(400 * time.Millisecond):
		}
	}
	if lastErr != nil {
		return fmt.Errorf("探测 %s 超时: %w", rawURL, lastErr)
	}
	return fmt.Errorf("探测 %s 超时", rawURL)
}

// ResolveHostedAppEndpoint 定位本地平台受管部署容器并返回控制面真实可达的上游地址，
// 用于容器化控制面场景下将 127.0.0.1 宿主映射地址解析为可直连的容器内网端点并打通网络。
func (w *Worker) ResolveHostedAppEndpoint(ctx context.Context, orgID, slug, hintURL string) (string, bool) {
	if w == nil || w.deps.Sandbox == nil {
		return "", false
	}
	drv, err := w.deps.Sandbox.Driver("docker")
	if err != nil {
		return "", false
	}
	dockerDrv, ok := drv.(*docker.Driver)
	if !ok {
		return "", false
	}
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	endpoint, err := dockerDrv.ResolveDeployEndpoint(probeCtx, orgID, slug, hintURL)
	if err != nil || strings.TrimSpace(endpoint) == "" {
		return "", false
	}
	return strings.TrimSpace(endpoint), true
}

// persistDeployAccessURL 将部署产出的真实访问地址注册到平台托管反代并持久化至项目环境表，
// 本机容器/回环地址自动挂载为 /apps/<slug>/ 供统一访问，外部服务器地址则直接保留。
func (w *Worker) persistDeployAccessURL(ctx context.Context, orgID, projectID, slug, envKind, providerName, rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	isPlatform := providerName == "" || providerName == "docker_local"
	upstreamURL := rawURL
	if isPlatform && isSafeStaticSlug(slug) && (upstreamURL == "" || isLoopbackURL(upstreamURL)) {
		if resolved, ok := w.ResolveHostedAppEndpoint(ctx, orgID, slug, upstreamURL); ok {
			upstreamURL = resolved
		}
	}
	proxyRegistered := false
	if upstreamURL != "" && w.deps.Preview != nil && isSafeStaticSlug(slug) && isPlatform &&
		(strings.HasPrefix(strings.ToLower(upstreamURL), "http://") || strings.HasPrefix(strings.ToLower(upstreamURL), "https://")) {
		if rerr := w.deps.Preview.Register(ctx, orgID, preview.HostedAppKey(orgID, slug), upstreamURL); rerr == nil {
			proxyRegistered = true
		}
	}

	persisted := rawURL
	if proxyRegistered && (rawURL == "" || isLoopbackURL(rawURL) || isPlatform) {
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
