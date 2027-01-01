// 合并冲突解决智能体：在隔离沙箱中结合双侧改动语义解决 Git 合并冲突、验证构建与测试并完成提交。
package agent

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"pine/internal/agent/harness"
	"pine/internal/domain"
	"pine/internal/llm"
	"pine/internal/sandbox"
)

// RepoConflictContext 描述单个受管或外部仓库在沙箱中的冲突现状。
type RepoConflictContext struct {
	RepoName        string   `json:"repo_name"`
	MountPath       string   `json:"mount_path"`
	ConflictedFiles []string `json:"conflicted_files"`
	GitStatus       string   `json:"git_status,omitempty"`
}

// MergeConflictRequest 描述一次由 AI 解决 Git 合并冲突并完成提交的任务上下文。
type MergeConflictRequest struct {
	SandboxID            string
	Engine               EngineConfig
	ProjectName          string
	ProjectType          string
	TechStack            []string
	InstallCmd           string
	BuildCmd             string
	TestCmd              string
	CodingGuidelines     string
	DefaultBranch        string
	FeatureBranch        string
	RequirementSeq       int
	RequirementTitle     string
	RequirementDesc      string
	ClarifiedPRD         string
	AcceptanceCriteria   string
	Conflicts            []RepoConflictContext
	ExtraFeedback        string // 上一轮校验未通过时的客观报错反馈（如残留冲突标记或构建失败输出）
	SandboxDriver        string
	Timeout              time.Duration
	MaxTotalTokens       int64
	PromptCacheKey       string
	OrganizationID       string
	ProjectID            string
	RequirementID        string
	MemoryIndex          string
	MemoryStore          MemoryStore
	SteerProvider        harness.SteerProvider
	OnTodosUpdate        func([]domain.AgentTodo)
	OnTurnComplete       func(turn int, toolCalls int, msgs []llm.Message, totalIn, totalOut, lastIn int64)
	LLMRequest           llm.ChatRequest
	ReadOnlyLLMRequest   *llm.ChatRequest
	CompactionLLMRequest *llm.ChatRequest
	OnEvent              func(Event)
}

// MergeConflictResult 记录冲突解决智能体的执行结果与统计。
type MergeConflictResult struct {
	Summary         string
	Messages        []llm.Message
	Turns           int
	ToolCalls       int
	Additions       int
	Deletions       int
	TokenInput      int64
	TokenOutput     int64
	LastInputTokens int64
	StopReason      string // completed | canceled | timeout
	FileChanges     []domain.FileChange
}

// MergeConflictAgent 负责在多需求并发合入主分支遇到冲突时，于隔离沙箱内自主解决冲突、验证工程完整性并提交。
type MergeConflictAgent struct {
	runner  *harness.Runner
	gateway *llm.Gateway
}

// NewMergeConflictAgent 创建合并冲突解决智能体实例。
func NewMergeConflictAgent(gateway *llm.Gateway) *MergeConflictAgent {
	return &MergeConflictAgent{
		runner:  harness.NewRunner(gateway),
		gateway: gateway,
	}
}

// Execute 按当前系统 AI 引擎（builtin | codex | antigravity）在沙箱内解决全部 Git 合并冲突并完成提交。
func (a *MergeConflictAgent) Execute(ctx context.Context, sbx sandbox.Provider, req MergeConflictRequest) (*MergeConflictResult, error) {
	if req.Engine.IsExternal() {
		return a.executeWithExternalEngine(ctx, sbx, req)
	}

	state := newCodingToolState()
	tools := buildCodingToolRegistry(sbx, req.SandboxID, state)
	if req.MemoryStore != nil {
		RegisterMemoryTools(tools, req.MemoryStore, MemoryToolOptions{
			OrganizationID: req.OrganizationID,
			ProjectID:      req.ProjectID,
			RequirementID:  req.RequirementID,
			ReadOnly:       true,
			AllowOrgWrite:  false,
		})
	}

	mainLLM := req.LLMRequest
	if strings.TrimSpace(req.PromptCacheKey) != "" && strings.TrimSpace(mainLLM.PromptCacheKey) == "" {
		mainLLM.PromptCacheKey = strings.TrimSpace(req.PromptCacheKey)
	}
	compactLLM := req.CompactionLLMRequest
	if compactLLM == nil {
		compactLLM = req.ReadOnlyLLMRequest
	}
	maxTokens := req.MaxTotalTokens
	if maxTokens <= 0 {
		maxTokens = 2_000_000
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}

	var todosMu sync.Mutex
	var latestTodos []domain.AgentTodo
	harness.RegisterCollabTools(tools, harness.CollabOptions{
		Runner:               a.runner,
		ParentAgentID:        "merge-resolver",
		CurrentDepth:         0,
		BaseLLMRequest:       mainLLM,
		ReadOnlyLLMRequest:   req.ReadOnlyLLMRequest,
		CompactionLLMRequest: compactLLM,
		ParentMaxTokens:      maxTokens,
		BaseSystemHint:       buildMergeConflictEnvSummary(req),
		OnTodosUpdate: func(todos []domain.AgentTodo) {
			todosMu.Lock()
			latestTodos = append([]domain.AgentTodo(nil), todos...)
			todosMu.Unlock()
			if req.OnTodosUpdate != nil {
				req.OnTodosUpdate(todos)
			}
		},
	})

	stateAnchorProvider := func() string {
		todosMu.Lock()
		todosSnap := append([]domain.AgentTodo(nil), latestTodos...)
		todosMu.Unlock()
		if len(todosSnap) == 0 {
			return ""
		}
		var sb strings.Builder
		sb.WriteString("当前任务清单：\n")
		for _, td := range todosSnap {
			fmt.Fprintf(&sb, "- [%s] %s\n", td.Status, td.Title)
		}
		return strings.TrimSpace(sb.String())
	}

	runRes, err := a.runner.Run(ctx, harness.RunRequest{
		AgentID:              "merge-resolver",
		ContextWindowTokens:  llm.ResolveContextWindowTokens(mainLLM.Model),
		LLMRequest:           mainLLM,
		CompactionLLMRequest: compactLLM,
		SystemPrompt:         buildMergeConflictSystemPrompt(req),
		Messages:             []llm.Message{{Role: "user", Content: buildMergeConflictUserPrompt(req)}},
		Tools:                tools,
		Timeout:              timeout,
		MaxTotalTokens:       maxTokens,
		SteerProvider:        req.SteerProvider,
		StateAnchorProvider:  stateAnchorProvider,
		PostCompactRestoreProvider: func() string {
			return state.fileCache.buildPostCompactRestore(ctx, sbx, req.SandboxID)
		},
		ToolResultPersister: buildSandboxToolResultPersister(sbx, req.SandboxID),
		OnTurnComplete:      req.OnTurnComplete,
		OnEvent: func(ev harness.Event) {
			if req.OnEvent != nil {
				req.OnEvent(Event{
					Kind:          ev.Kind,
					Text:          ev.Text,
					AgentID:       ev.AgentID,
					ParentAgentID: ev.ParentAgentID,
					ToolName:      ev.ToolName,
					Meta:          ev.Meta,
				})
			}
		},
	})

	changes := state.snapshot()
	var adds, dels int
	for _, fc := range changes {
		adds += fc.Additions
		dels += fc.Deletions
	}
	if err != nil {
		if runRes != nil {
			return &MergeConflictResult{
				Messages:        runRes.Messages,
				Turns:           runRes.Turns,
				ToolCalls:       runRes.ToolCalls,
				Additions:       adds,
				Deletions:       dels,
				TokenInput:      runRes.TokenInput,
				TokenOutput:     runRes.TokenOutput,
				LastInputTokens: runRes.LastInputTokens,
				StopReason:      runRes.StopReason,
				FileChanges:     changes,
			}, err
		}
		return nil, err
	}

	summary := strings.TrimSpace(runRes.Summary)
	if summary == "" {
		summary = fmt.Sprintf("已完成冲突解决与提交（%d 轮推理 · %d 次工具调用）", runRes.Turns, runRes.ToolCalls)
	}
	return &MergeConflictResult{
		Summary:         summary,
		Messages:        runRes.Messages,
		Turns:           runRes.Turns,
		ToolCalls:       runRes.ToolCalls,
		Additions:       adds,
		Deletions:       dels,
		TokenInput:      runRes.TokenInput,
		TokenOutput:     runRes.TokenOutput,
		LastInputTokens: runRes.LastInputTokens,
		StopReason:      runRes.StopReason,
		FileChanges:     changes,
	}, nil
}

func (a *MergeConflictAgent) executeWithExternalEngine(ctx context.Context, sbx sandbox.Provider, req MergeConflictRequest) (*MergeConflictResult, error) {
	prompt := buildMergeConflictSystemPrompt(req) + "\n\n" + buildMergeConflictUserPrompt(req)
	runRes, err := runSandboxEngine(ctx, a.gateway, sbx, req.SandboxID, req.Engine, sandboxEngineRunOpts{
		Prompt:        prompt,
		ReadOnly:      false,
		Timeout:       req.Timeout,
		OnEvent:       req.OnEvent,
		OnTodosUpdate: req.OnTodosUpdate,
	})
	if err != nil {
		return nil, err
	}
	summary := strings.TrimSpace(runRes.Output)
	if summary == "" {
		summary = req.Engine.DisplayLabel() + " 已完成合并冲突解决与提交。"
	}
	return &MergeConflictResult{
		Summary:     summary,
		Turns:       max(1, runRes.Turns),
		ToolCalls:   runRes.ToolCalls,
		TokenInput:  runRes.TokenInput,
		TokenOutput: runRes.TokenOutput,
		StopReason:  runRes.StopReason,
	}, nil
}

func buildMergeConflictEnvSummary(req MergeConflictRequest) string {
	var sb strings.Builder
	sb.WriteString("【沙箱环境与仓库事实】\n")
	if req.SandboxDriver == "cloud" {
		sb.WriteString("- 沙箱环境：云端 Linux 隔离沙箱（工作区根路径 `/workspace`）。\n")
	} else {
		sb.WriteString("- 沙箱环境：Linux Docker 隔离容器（工作区根路径 `/workspace`），预装 git / rg / fd / jq 等工具。\n")
	}
	if p := strings.TrimSpace(req.ProjectName); p != "" {
		sb.WriteString("- 项目名称：" + p + "\n")
	}
	if pt := strings.TrimSpace(req.ProjectType); pt != "" {
		sb.WriteString("- 项目形态：" + pt + "\n")
	}
	if len(req.TechStack) > 0 {
		sb.WriteString("- 技术栈：" + strings.Join(req.TechStack, ", ") + "\n")
	}
	sb.WriteString(fmt.Sprintf("- 目标主分支：`%s`；当前需求分支：`%s`\n", req.DefaultBranch, req.FeatureBranch))
	if s := strings.TrimSpace(req.InstallCmd); s != "" {
		sb.WriteString("- 依赖安装命令：" + s + "\n")
	}
	if s := strings.TrimSpace(req.BuildCmd); s != "" {
		sb.WriteString("- 构建命令：" + s + "\n")
	}
	if s := strings.TrimSpace(req.TestCmd); s != "" {
		sb.WriteString("- 测试命令：" + s + "\n")
	}
	return sb.String()
}

// buildMergeConflictSystemPrompt 构造目标驱动的冲突解决系统提示：
// 只陈述客观现实与期望达成的最终状态，不限制具体排错与合并操作路径。
func buildMergeConflictSystemPrompt(req MergeConflictRequest) string {
	var sb strings.Builder
	sb.WriteString("你是研发平台内的自治软件工程师，负责在多需求并发验收合并出现 Git 冲突时完成冲突融合、工程验证与提交。\n\n")
	sb.WriteString(buildMergeConflictEnvSummary(req))
	sb.WriteString("\n【期望达成的最终结果】\n")
	sb.WriteString(fmt.Sprintf("- 沙箱中各冲突仓库已基于当前需求分支 `%s` 发起对最新主分支 `origin/%s` 的合并并停留在冲突态；最终状态必须彻底解决全部合并冲突，既完整保留主分支已合入的其他并发需求能力，又完整实现当前需求变更。\n", req.FeatureBranch, req.DefaultBranch))
	sb.WriteString("- 不允许通过 `git merge --abort` 放弃合并，也不允许粗暴丢弃任一侧有效改动来绕过冲突；不允许残留任何 Git 冲突标记（`<<<<<<<`、`=======`、`>>>>>>>`）或未合并索引条目。\n")
	sb.WriteString("- 合并后的代码能够通过项目构建与既有自动化测试；如有临时验证产物须放在 `/tmp`，不得污染仓库工作区。\n")
	sb.WriteString(fmt.Sprintf("- 每个冲突仓库均已在 `%s` 分支完成合并提交（`HEAD` 以 `origin/%s` 为祖先且工作区干净）；平台会在你完成后自动执行远端推送、主分支合入与不可变版本打标，无需索要 Git 凭据或自行 `git push`。\n", req.FeatureBranch, req.DefaultBranch))
	sb.WriteString("- 全程使用中文输出思考与过程说明，最后给出简洁清晰的中文总结，说明解决了哪些冲突文件以及双侧改动是如何融合的。\n")

	if g := strings.TrimSpace(req.CodingGuidelines); g != "" {
		sb.WriteString("\n【项目约束与参考规范】\n")
		sb.WriteString(g)
		sb.WriteString("\n")
	}
	if req.MemoryStore != nil || strings.TrimSpace(req.MemoryIndex) != "" {
		sb.WriteString(FormatMemoryPromptSection(req.MemoryIndex))
	}
	return sb.String()
}

func buildMergeConflictUserPrompt(req MergeConflictRequest) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "当前待合入需求：#%d %s\n", req.RequirementSeq, strings.TrimSpace(req.RequirementTitle))
	if prd := strings.TrimSpace(req.ClarifiedPRD); prd != "" {
		fmt.Fprintf(&sb, "\n【已确认的需求说明】\n%s\n", prd)
	} else if d := strings.TrimSpace(req.RequirementDesc); d != "" {
		fmt.Fprintf(&sb, "\n【需求描述】\n%s\n", d)
	}
	if ac := strings.TrimSpace(req.AcceptanceCriteria); ac != "" {
		fmt.Fprintf(&sb, "\n【验收标准】\n%s\n", ac)
	}

	sb.WriteString("\n【存在合并冲突的仓库与文件】\n")
	for _, c := range req.Conflicts {
		fmt.Fprintf(&sb, "- 仓库 `%s`（沙箱路径 `/workspace/%s`）\n", c.RepoName, c.MountPath)
		if len(c.ConflictedFiles) > 0 {
			sb.WriteString("  冲突文件：\n")
			for _, f := range c.ConflictedFiles {
				fmt.Fprintf(&sb, "  - %s\n", f)
			}
		}
		if st := strings.TrimSpace(c.GitStatus); st != "" {
			fmt.Fprintf(&sb, "  git status:\n```\n%s\n```\n", st)
		}
	}

	if fb := strings.TrimSpace(req.ExtraFeedback); fb != "" {
		fmt.Fprintf(&sb, "\n【上一轮合并校验反馈】\n%s\n", fb)
	}
	return sb.String()
}
