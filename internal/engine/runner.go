package engine

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"pine/internal/domain"
	"pine/internal/llm"
	"pine/internal/sandbox"
)

const (
	steerPollInterval = 250 * time.Millisecond
	maxSteerRounds    = 12
)

// ExecEnv 封装单次系统引擎运行的沙箱上下文、按需临时目录与事件上报能力，供全部引擎驱动复用。
type ExecEnv struct {
	Gateway    *llm.Gateway
	Sandbox    sandbox.Provider
	SandboxID  string
	RunTmpDir  string
	PromptFile string
	Start      time.Time
	Emit       func(Event)
	OnTodos    func([]domain.AgentTodo)

	tmpMu      sync.Mutex
	tmpCreated bool
	tmpSeq     int
}

// PrepareTempPrompt 为外部 CLI 引擎按需在沙箱 /tmp 下创建受限隔离目录并写入初始 prompt.md；
// 内置引擎无需调用该方法，从而避免无意义的沙箱 Exec 开销。
func (e *ExecEnv) PrepareTempPrompt(ctx context.Context, prompt string) error {
	if e.Sandbox == nil || strings.TrimSpace(e.SandboxID) == "" {
		return errors.New("缺少可用的隔离沙箱实例，无法运行外部系统 AI 引擎")
	}
	e.tmpMu.Lock()
	already := e.tmpCreated
	e.tmpMu.Unlock()
	if already {
		return nil
	}

	runTmpDir := "/tmp/pine-engine-home-" + RandomHex(8)
	initRes, err := e.Sandbox.Exec(ctx, e.SandboxID, sandbox.ExecCmd{
		Command: fmt.Sprintf("mkdir -p %s %s %s %s %s && chmod 700 %s",
			ShellQuote(runTmpDir),
			ShellQuote(runTmpDir+"/.gemini/antigravity-cli"),
			ShellQuote(runTmpDir+"/.codex"),
			ShellQuote(runTmpDir+"/.codebuddy"),
			ShellQuote(runTmpDir+"/.cursor"),
			ShellQuote(runTmpDir),
		),
		Timeout: 15 * time.Second,
	}, nil)
	if err != nil || (initRes != nil && initRes.ExitCode != 0) {
		return fmt.Errorf("初始化引擎隔离临时目录失败: %v", FirstErr(err, initRes))
	}

	e.tmpMu.Lock()
	e.RunTmpDir = runTmpDir
	e.PromptFile = runTmpDir + "/prompt.md"
	e.tmpCreated = true
	e.tmpMu.Unlock()

	if err := writeBase64File(ctx, e.Sandbox, e.SandboxID, e.PromptFile, []byte(prompt)); err != nil {
		return fmt.Errorf("写入引擎任务上下文失败: %w", err)
	}
	return nil
}

// WriteTempFile 在本次运行的隔离临时目录下写入受限文件（如运行中纠偏 steer 提示文件）。
func (e *ExecEnv) WriteTempFile(ctx context.Context, name string, content []byte) (string, error) {
	if e.RunTmpDir == "" {
		return "", errors.New("尚未初始化引擎临时目录")
	}
	dst := e.RunTmpDir + "/" + strings.TrimPrefix(name, "/")
	if err := writeBase64File(ctx, e.Sandbox, e.SandboxID, dst, content); err != nil {
		return "", err
	}
	return dst, nil
}

// StageAttachments 将带有 Base64 内容的多模态附件（设计稿/截图等）写入本次运行的隔离临时目录，
// 返回图片附件路径列表与全部落盘附件路径列表，并在任务结束时随 RunTmpDir 自动清理。
func (e *ExecEnv) StageAttachments(ctx context.Context, attachments []AttachmentFile) (imagePaths []string, allPaths []string) {
	if e.RunTmpDir == "" || len(attachments) == 0 {
		return nil, nil
	}
	attDir := e.RunTmpDir + "/attachments"
	for i, att := range attachments {
		rawB64 := strings.TrimSpace(att.ContentBase64)
		if rawB64 == "" {
			continue
		}
		if idx := strings.Index(rawB64, ","); strings.HasPrefix(rawB64, "data:") && idx >= 0 {
			rawB64 = rawB64[idx+1:]
		}
		decoded, err := base64.StdEncoding.DecodeString(rawB64)
		if err != nil || len(decoded) == 0 || len(decoded) > 8*1024*1024 {
			continue
		}
		safeName := sanitizeAttachmentFilename(att.Name, i+1)
		dst := attDir + "/" + safeName
		if err := WriteSandboxFile(ctx, e, dst, decoded, ""); err != nil {
			continue
		}
		allPaths = append(allPaths, dst)
		mime := strings.ToLower(strings.TrimSpace(att.MimeType))
		kind := strings.ToLower(strings.TrimSpace(att.Kind))
		if strings.HasPrefix(mime, "image/") || kind == "image" || kind == "mockup" {
			imagePaths = append(imagePaths, dst)
		}
	}
	return imagePaths, allPaths
}

// AppendPromptPaths 将落盘至沙箱临时目录的参考附件路径追加写入 prompt.md，便于各引擎按需直接读取图片/文档原件。
func (e *ExecEnv) AppendPromptPaths(ctx context.Context, paths []string) {
	if e.PromptFile == "" || len(paths) == 0 {
		return
	}
	var sb strings.Builder
	sb.WriteString("\n\n## 沙箱内多模态参考附件文件（可直接读取查看）\n")
	for _, p := range paths {
		fmt.Fprintf(&sb, "- %s\n", p)
	}
	b64 := base64.StdEncoding.EncodeToString([]byte(sb.String()))
	_, _ = e.Sandbox.Exec(ctx, e.SandboxID, sandbox.ExecCmd{
		Command: fmt.Sprintf(`printf '%%s' "$PINE_ATT_B64" | base64 -d >> %s`, ShellQuote(e.PromptFile)),
		Env:     map[string]string{"PINE_ATT_B64": b64},
		Timeout: 10 * time.Second,
	}, nil)
}

func sanitizeAttachmentFilename(raw string, seq int) string {
	var sb strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			sb.WriteRune(r)
		} else {
			sb.WriteByte('_')
		}
	}
	name := strings.Trim(sb.String(), "._-")
	if name == "" {
		return fmt.Sprintf("attachment-%d.bin", seq)
	}
	return fmt.Sprintf("%d-%s", seq, name)
}

func (e *ExecEnv) nextSteerFile(ctx context.Context, content string) (string, error) {
	e.tmpMu.Lock()
	e.tmpSeq++
	seq := e.tmpSeq
	e.tmpMu.Unlock()
	return e.WriteTempFile(ctx, fmt.Sprintf("steer-%d.md", seq), []byte(content))
}

// Cleanup 在任务结束时销毁本次运行创建的 /tmp 隔离目录。
func (e *ExecEnv) Cleanup(ctx context.Context) {
	e.tmpMu.Lock()
	dir := e.RunTmpDir
	created := e.tmpCreated
	e.tmpCreated = false
	e.tmpMu.Unlock()
	if !created || dir == "" || e.Sandbox == nil || strings.TrimSpace(e.SandboxID) == "" {
		return
	}
	cleanCtx, cleanCancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cleanCancel()
	_, _ = e.Sandbox.Exec(cleanCtx, e.SandboxID, sandbox.ExecCmd{
		Command: "rm -rf -- " + ShellQuote(dir),
		Timeout: 8 * time.Second,
	}, nil)
}

// ProbeProjectHome 检测沙箱是否挂载了指定项目级持久化卷；可用时确保子目录存在并返回项目卷路径，否则回退本次运行临时目录。
func (e *ExecEnv) ProbeProjectHome(ctx context.Context, projectVolDir, subDir string) (string, bool) {
	probeRes, probeErr := e.Sandbox.Exec(ctx, e.SandboxID, sandbox.ExecCmd{
		Command: fmt.Sprintf(`if [ -d %s ] && [ -w %s ]; then mkdir -p %s && chmod 700 %s && echo "PROJECT_VOL"; fi`,
			ShellQuote(projectVolDir),
			ShellQuote(projectVolDir),
			ShellQuote(projectVolDir+"/"+strings.TrimPrefix(subDir, "/")),
			ShellQuote(projectVolDir),
		),
		Timeout: 10 * time.Second,
	}, nil)
	if probeErr == nil && probeRes != nil && probeRes.ExitCode == 0 && strings.Contains(probeRes.Stdout, "PROJECT_VOL") {
		return projectVolDir, true
	}
	return e.RunTmpDir, false
}

// WrapFileLock 使用 flock 对项目实例卷的并发初始化写入加排他锁（容器缺少 flock 时自动降级直接执行）。
func WrapFileLock(lockFilePath, body string) string {
	return fmt.Sprintf(`if command -v flock >/dev/null 2>&1; then (flock -x 9; %s) 9>%s; else %s; fi`,
		body, ShellQuote(lockFilePath), body)
}

// EnsureInstalled 执行引擎 CLI 安装/探测脚本并将 `[pine-engine]` 前缀进度行转发至事件流。
func (e *ExecEnv) EnsureInstalled(ctx context.Context, installCmd string, env map[string]string, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 4 * time.Minute
	}
	res, err := e.Sandbox.Exec(ctx, e.SandboxID, sandbox.ExecCmd{
		Command: installCmd,
		Env:     env,
		Timeout: timeout,
	}, func(_, chunk string) {
		for line := range strings.SplitSeq(strings.TrimSpace(chunk), "\n") {
			if msg, ok := strings.CutPrefix(strings.TrimSpace(line), "[pine-engine]"); ok {
				e.Emit(Event{Kind: "info", Text: strings.TrimSpace(msg)})
			}
		}
	})
	if err != nil || (res != nil && res.ExitCode != 0) {
		return FirstErr(err, res)
	}
	return nil
}

// ParsedLine 描述外部 CLI 单行流式 JSON 输出的统一解析结果。
type ParsedLine struct {
	Event        *Event
	SummaryChunk string
	FullResult   string
	AgentMessage string
	FatalError   string
	SessionID    string
	IsTool       bool
	TurnDone     bool
	Todos        []domain.AgentTodo
	InputTokens  int64
	CachedTokens int64
	OutputTokens int64
}

// StreamRunSpec 描述运行外部 CLI 流式命令并收集结果（含可选基于会话续跑的实时 Steer 纠偏）所需的参数。
type StreamRunSpec struct {
	EngineType       string
	EngineLabel      string
	DefaultModelName string
	ModelOverride    string
	Command          string
	// ResumeCommand 可选：收到运行中 Steer 指令后，基于已捕获的 sessionID 与新 steer 文件路径构造续跑命令；
	// 留空时仅执行单轮。
	ResumeCommand    func(sessionID, steerPromptFile string) string
	InitialSessionID string
	Env              map[string]string
	AccumulateTokens bool
	SteerProvider    SteerProvider
	ParseLine        func(line string) ParsedLine
}

// InteractiveStreamSpec 描述基于可写 stdin 双向 stream-json 长连接执行外部 CLI（如 CodeBuddy `--input-format stream-json`）的参数。
type InteractiveStreamSpec struct {
	EngineType       string
	EngineLabel      string
	DefaultModelName string
	ModelOverride    string
	Command          string
	InitialSessionID string
	Env              map[string]string
	InitialPrompt    string
	AccumulateTokens bool
	SteerProvider    SteerProvider
	FormatInputLine  func(prompt string) ([]byte, error)
	ParseLine        func(line string) ParsedLine
}

type streamAccumulator struct {
	mu           sync.Mutex
	lineBuf      strings.Builder
	textBuf      strings.Builder
	resultText   string
	agentMsg     string
	fatalErr     string
	sessionID    string
	turns        int
	toolCalls    int
	tokIn        int64
	cachedIn     int64
	tokOut       int64
	stderrLines  []string
	accumTokens  bool
	parseLine    func(string) ParsedLine
	emit         func(Event)
	onTodos      func([]domain.AgentTodo)
	onTurnResult func()
}

func (a *streamAccumulator) handleLine(rawLine string) {
	line := strings.TrimSpace(rawLine)
	if line == "" || a.parseLine == nil {
		return
	}
	parsed := a.parseLine(line)
	turnDone := false
	a.mu.Lock()
	if parsed.TurnDone {
		a.turns++
		turnDone = true
	}
	if parsed.IsTool {
		a.toolCalls++
	}
	if parsed.SummaryChunk != "" {
		a.textBuf.WriteString(parsed.SummaryChunk)
	}
	if parsed.FullResult != "" {
		a.resultText = parsed.FullResult
	}
	if parsed.AgentMessage != "" {
		a.agentMsg = parsed.AgentMessage
	}
	if parsed.FatalError != "" {
		a.fatalErr = parsed.FatalError
	}
	if parsed.SessionID != "" {
		a.sessionID = parsed.SessionID
	}
	if a.accumTokens {
		if parsed.InputTokens > 0 {
			a.tokIn += parsed.InputTokens
		}
		if parsed.CachedTokens > 0 {
			a.cachedIn += parsed.CachedTokens
		}
		if parsed.OutputTokens > 0 {
			a.tokOut += parsed.OutputTokens
		}
	} else {
		if parsed.InputTokens > 0 {
			a.tokIn = parsed.InputTokens
		}
		if parsed.CachedTokens > 0 {
			a.cachedIn = parsed.CachedTokens
		}
		if parsed.OutputTokens > 0 {
			a.tokOut = parsed.OutputTokens
		}
	}
	a.mu.Unlock()

	if parsed.Event != nil && a.emit != nil {
		a.emit(*parsed.Event)
	}
	if len(parsed.Todos) > 0 && a.onTodos != nil {
		a.onTodos(parsed.Todos)
	}
	if turnDone && a.onTurnResult != nil {
		a.onTurnResult()
	}
}

func (a *streamAccumulator) onChunk(stream, chunk string) {
	if stream == "stderr" {
		a.mu.Lock()
		for l := range strings.SplitSeq(chunk, "\n") {
			if t := strings.TrimSpace(l); t != "" {
				a.stderrLines = append(a.stderrLines, t)
				if len(a.stderrLines) > 30 {
					a.stderrLines = a.stderrLines[len(a.stderrLines)-30:]
				}
			}
		}
		a.mu.Unlock()
		return
	}
	a.mu.Lock()
	a.lineBuf.WriteString(chunk)
	data := a.lineBuf.String()
	parts := strings.Split(data, "\n")
	a.lineBuf.Reset()
	if len(parts) > 0 {
		a.lineBuf.WriteString(parts[len(parts)-1])
	}
	a.mu.Unlock()
	for _, p := range parts[:max(0, len(parts)-1)] {
		a.handleLine(p)
	}
}

func (a *streamAccumulator) flush() {
	a.mu.Lock()
	rem := a.lineBuf.String()
	a.lineBuf.Reset()
	a.mu.Unlock()
	if strings.TrimSpace(rem) != "" {
		a.handleLine(rem)
	}
}

func (a *streamAccumulator) resetRoundTransient() {
	a.mu.Lock()
	a.lineBuf.Reset()
	a.fatalErr = ""
	a.stderrLines = nil
	a.mu.Unlock()
}

func (a *streamAccumulator) getSessionID() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sessionID
}

func (a *streamAccumulator) finalOutput() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if s := strings.TrimSpace(a.resultText); s != "" {
		return s
	}
	if s := strings.TrimSpace(a.agentMsg); s != "" {
		return s
	}
	return strings.TrimSpace(a.textBuf.String())
}

func drainCleanSteers(provider SteerProvider) []string {
	if provider == nil {
		return nil
	}
	var out []string
	for _, s := range provider() {
		if t := strings.TrimSpace(s); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// RunStreamingCommand 在沙箱 /workspace 目录中执行外部 CLI 命令；
// 当提供 SteerProvider 与 ResumeCommand 时，支持运行中实时检测人工纠偏并中断当前轮后无缝恢复同一会话继续执行。
func (e *ExecEnv) RunStreamingCommand(ctx context.Context, spec StreamRunSpec) (*RunResult, error) {
	acc := &streamAccumulator{
		sessionID:   strings.TrimSpace(spec.InitialSessionID),
		accumTokens: spec.AccumulateTokens,
		parseLine:   spec.ParseLine,
		emit:        e.Emit,
		onTodos:     e.OnTodos,
	}

	curCmd := spec.Command
	canResumeSteer := spec.SteerProvider != nil && spec.ResumeCommand != nil

	var lastExecRes *sandbox.ExecResult
	var lastExecErr error

	for round := 0; round <= maxSteerRounds; round++ {
		acc.resetRoundTransient()

		turnCtx, turnCancel := context.WithCancel(ctx)
		var steerMu sync.Mutex
		var interruptedBySteers []string
		stopPoller := make(chan struct{})

		if canResumeSteer {
			go func() {
				ticker := time.NewTicker(steerPollInterval)
				defer ticker.Stop()
				for {
					select {
					case <-stopPoller:
						return
					case <-turnCtx.Done():
						return
					case <-ticker.C:
						steers := drainCleanSteers(spec.SteerProvider)
						if len(steers) == 0 {
							continue
						}
						steerMu.Lock()
						interruptedBySteers = append(interruptedBySteers, steers...)
						steerMu.Unlock()
						for _, st := range steers {
							e.Emit(Event{Kind: "steer", Text: "收到人工纠偏指令，正在调整当前执行方向：" + st})
						}
						turnCancel()
						return
					}
				}
			}()
		}

		execRes, execErr := e.Sandbox.Exec(turnCtx, e.SandboxID, sandbox.ExecCmd{
			Command: curCmd,
			WorkDir: "/workspace",
			Env:     spec.Env,
		}, acc.onChunk)
		close(stopPoller)
		turnCancel()
		acc.flush()

		lastExecRes = execRes
		lastExecErr = execErr

		if ctx.Err() != nil {
			break
		}

		// 检查运行期间或轮次刚结束时是否收到人工纠偏指令。
		steerMu.Lock()
		nextSteers := append([]string(nil), interruptedBySteers...)
		steerMu.Unlock()
		if canResumeSteer {
			if extra := drainCleanSteers(spec.SteerProvider); len(extra) > 0 {
				for _, st := range extra {
					e.Emit(Event{Kind: "steer", Text: "收到人工纠偏指令：" + st})
				}
				nextSteers = append(nextSteers, extra...)
			}
		}
		if len(nextSteers) > 0 && canResumeSteer && round < maxSteerRounds {
			steerPrompt := "用户运行中纠偏指令（请立即按以下最新要求调整并继续完成任务）：\n- " + strings.Join(nextSteers, "\n- ")
			steerFile, werr := e.nextSteerFile(ctx, steerPrompt)
			if werr != nil {
				return nil, fmt.Errorf("写入纠偏指令文件失败: %w", werr)
			}
			curCmd = spec.ResumeCommand(acc.getSessionID(), steerFile)
			continue
		}
		break
	}

	return e.finalizeStreamResult(ctx, spec.EngineType, spec.EngineLabel, spec.DefaultModelName, spec.ModelOverride, acc, lastExecRes, lastExecErr)
}

// RunInteractiveStreamJSON 使用沙箱双向 stdin 管道运行支持 `--input-format stream-json` 的外部 CLI：
// 初始任务与运行中人工纠偏指令（SteerProvider）均通过实时 NDJSON 写入同一长连接进程，无需重启进程。
func (e *ExecEnv) RunInteractiveStreamJSON(ctx context.Context, spec InteractiveStreamSpec) (*RunResult, error) {
	ip, ok := e.Sandbox.(sandbox.InteractiveExecProvider)
	if !ok || spec.FormatInputLine == nil {
		return nil, errors.New("当前沙箱驱动不支持双向 stdin 交互执行")
	}

	var (
		turnMu        sync.Mutex
		inFlightTurns = 1
		stdinClosed   bool
	)
	var ix sandbox.InteractiveExec

	maybeCloseStdin := func() {
		turnMu.Lock()
		if stdinClosed || inFlightTurns > 0 || ix == nil {
			turnMu.Unlock()
			return
		}
		// 关闭前再做一次原子探查，防止刚好有一条 Steer 入队。
		if extra := drainCleanSteers(spec.SteerProvider); len(extra) > 0 {
			inFlightTurns += len(extra)
			turnMu.Unlock()
			for _, st := range extra {
				e.Emit(Event{Kind: "steer", Text: "收到人工纠偏指令（实时注入 stdin）：" + st})
				if payload, ferr := spec.FormatInputLine("用户运行中纠偏指令：\n" + st); ferr == nil {
					_, _ = ix.WriteStdin(payload)
				}
			}
			return
		}
		stdinClosed = true
		turnMu.Unlock()
		_ = ix.CloseStdin()
	}

	acc := &streamAccumulator{
		sessionID:   strings.TrimSpace(spec.InitialSessionID),
		accumTokens: spec.AccumulateTokens,
		parseLine:   spec.ParseLine,
		emit:        e.Emit,
		onTodos:     e.OnTodos,
		onTurnResult: func() {
			turnMu.Lock()
			if inFlightTurns > 0 {
				inFlightTurns--
			}
			turnMu.Unlock()
			maybeCloseStdin()
		},
	}

	var err error
	ix, err = ip.ExecInteractive(ctx, e.SandboxID, sandbox.ExecCmd{
		Command: spec.Command,
		WorkDir: "/workspace",
		Env:     spec.Env,
	}, acc.onChunk)
	if err != nil {
		return nil, fmt.Errorf("启动 %s 双向流式进程失败: %w", spec.EngineLabel, err)
	}
	defer func() { _ = ix.Close() }()

	initLine, err := spec.FormatInputLine(spec.InitialPrompt)
	if err != nil {
		return nil, fmt.Errorf("序列化初始输入失败: %w", err)
	}
	if _, err := ix.WriteStdin(initLine); err != nil {
		return nil, fmt.Errorf("写入初始任务流失败: %w", err)
	}

	stopPoller := make(chan struct{})
	if spec.SteerProvider != nil {
		go func() {
			ticker := time.NewTicker(steerPollInterval)
			defer ticker.Stop()
			for {
				select {
				case <-stopPoller:
					return
				case <-ctx.Done():
					return
				case <-ticker.C:
					turnMu.Lock()
					closed := stdinClosed
					turnMu.Unlock()
					if closed {
						return
					}
					steers := drainCleanSteers(spec.SteerProvider)
					if len(steers) == 0 {
						continue
					}
					for _, st := range steers {
						payload, ferr := spec.FormatInputLine("用户运行中纠偏指令：\n" + st)
						if ferr != nil {
							continue
						}
						turnMu.Lock()
						if stdinClosed {
							turnMu.Unlock()
							return
						}
						inFlightTurns++
						turnMu.Unlock()
						e.Emit(Event{Kind: "steer", Text: "收到人工纠偏指令（实时注入 stdin）：" + st})
						if _, werr := ix.WriteStdin(payload); werr != nil {
							turnMu.Lock()
							if inFlightTurns > 0 {
								inFlightTurns--
							}
							turnMu.Unlock()
							return
						}
					}
				}
			}
		}()
	}

	execRes, execErr := ix.Wait()
	close(stopPoller)
	acc.flush()

	return e.finalizeStreamResult(ctx, spec.EngineType, spec.EngineLabel, spec.DefaultModelName, spec.ModelOverride, acc, execRes, execErr)
}

func (e *ExecEnv) finalizeStreamResult(
	ctx context.Context,
	engineType, engineLabel, defaultModel, modelOverride string,
	acc *streamAccumulator,
	execRes *sandbox.ExecResult,
	execErr error,
) (*RunResult, error) {
	finalOut := acc.finalOutput()

	acc.mu.Lock()
	turns := acc.turns
	toolCalls := acc.toolCalls
	tokIn := acc.tokIn
	cachedIn := acc.cachedIn
	tokOut := acc.tokOut
	fatalErr := acc.fatalErr
	sessionID := acc.sessionID
	stderrLines := append([]string(nil), acc.stderrLines...)
	acc.mu.Unlock()

	if ctx.Err() != nil {
		reason := "canceled"
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			reason = "timeout"
		}
		return &RunResult{
			Output:       finalOut,
			Turns:        max(1, turns),
			ToolCalls:    toolCalls,
			TokenInput:   tokIn,
			CachedTokens: cachedIn,
			TokenOutput:  tokOut,
			StopReason:   reason,
			SessionID:    sessionID,
		}, nil
	}
	if execErr != nil || (execRes != nil && execRes.ExitCode != 0) || fatalErr != "" {
		errDetail := fatalErr
		if errDetail == "" {
			errDetail = strings.Join(stderrLines, " | ")
		}
		if errDetail == "" && execRes != nil {
			errDetail = strings.TrimSpace(execRes.Stderr)
		}
		if errDetail == "" && execErr != nil {
			errDetail = execErr.Error()
		}
		return nil, fmt.Errorf("%s 引擎执行失败: %s", engineLabel, TruncateText(errDetail, 400))
	}

	if e.Gateway != nil && (tokIn > 0 || tokOut > 0) {
		modelName := strings.TrimSpace(modelOverride)
		if modelName == "" {
			modelName = defaultModel
		}
		e.Gateway.RecordExternalUsage(ctx, engineType, modelName, tokIn, cachedIn, tokOut, time.Since(e.Start).Milliseconds())
	}

	return &RunResult{
		Output:       finalOut,
		Turns:        max(1, turns),
		ToolCalls:    toolCalls,
		TokenInput:   tokIn,
		CachedTokens: cachedIn,
		TokenOutput:  tokOut,
		StopReason:   "completed",
		SessionID:    sessionID,
	}, nil
}

func writeBase64File(ctx context.Context, sbx sandbox.Provider, sandboxID, dstPath string, data []byte) error {
	b64 := base64.StdEncoding.EncodeToString(data)
	res, err := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{
		Command: fmt.Sprintf(`printf '%%s' "$PINE_FILE_B64" | base64 -d > %s && chmod 600 %s`,
			ShellQuote(dstPath), ShellQuote(dstPath)),
		Env:     map[string]string{"PINE_FILE_B64": b64},
		Timeout: 15 * time.Second,
	}, nil)
	if err != nil || (res != nil && res.ExitCode != 0) {
		return FirstErr(err, res)
	}
	return nil
}

// NormalizeHTTPBaseURL 校验并规范化外部引擎的 HTTP(S) 端点地址：
// 拒绝非 http/https、内嵌凭据（user:pass@）或控制字符；requireHTTPS=true 时强制使用 https://。
func NormalizeHTTPBaseURL(raw string, requireHTTPS bool) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if len(trimmed) > 512 {
		return "", errors.New("API 端点地址长度不能超过 512 个字符")
	}
	for _, r := range trimmed {
		if r <= 0x20 || r == 0x7f {
			return "", errors.New("API 端点地址不能包含空白或控制字符")
		}
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("API 端点 URL 格式无效: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return "", errors.New("API 端点仅支持 http:// 或 https:// 协议")
	}
	if strings.TrimSpace(u.Host) == "" {
		return "", errors.New("API 端点缺少有效主机名")
	}
	if u.User != nil {
		return "", errors.New("API 端点不允许内嵌用户名或密码，请通过加密凭据字段提交密钥")
	}
	if requireHTTPS && scheme != "https" {
		return "", errors.New("该端点必须使用 https:// 协议")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	return strings.TrimRight(u.String(), "/"), nil
}

// ExtractUsageFromMap 从各主流 CLI 的 usage 对象中提取 input / cached / output Token 计数。
func ExtractUsageFromMap(obj map[string]any) (inT, cachedT, outT int64) {
	if obj == nil {
		return 0, 0, 0
	}
	usage, ok := obj["usage"].(map[string]any)
	if !ok {
		usage = obj
	}
	inT = AnyToInt64(usage["input_tokens"])
	if inT == 0 {
		inT = AnyToInt64(usage["prompt_tokens"])
	}
	if inT == 0 {
		inT = AnyToInt64(usage["inputTokens"])
	}
	cachedT = AnyToInt64(usage["cache_read_input_tokens"])
	if cachedT == 0 {
		cachedT = AnyToInt64(usage["cache_read_tokens"])
	}
	if cachedT == 0 {
		cachedT = AnyToInt64(usage["cached_input_tokens"])
	}
	if cachedT == 0 {
		cachedT = AnyToInt64(usage["cached_tokens"])
	}
	outT = AnyToInt64(usage["output_tokens"])
	if outT == 0 {
		outT = AnyToInt64(usage["completion_tokens"])
	}
	if outT == 0 {
		outT = AnyToInt64(usage["outputTokens"])
	}
	return inT, cachedT, outT
}

// ExtractAssistantContentBlocks 从通用 message.content 字符串或块数组中提取文本与工具调用名。
func ExtractAssistantContentBlocks(msgObj map[string]any) (text string, toolName string) {
	if msgObj == nil {
		return "", ""
	}
	if s, ok := msgObj["content"].(string); ok {
		return s, ""
	}
	blocks, ok := msgObj["content"].([]any)
	if !ok {
		return "", ""
	}
	var sb strings.Builder
	for _, b := range blocks {
		bm, ok := b.(map[string]any)
		if !ok {
			continue
		}
		bType, _ := bm["type"].(string)
		switch bType {
		case "text":
			if t, _ := bm["text"].(string); t != "" {
				sb.WriteString(t)
			}
		case "tool_use", "tool_call":
			if name, _ := bm["name"].(string); name != "" && toolName == "" {
				toolName = name
			}
		}
	}
	return sb.String(), toolName
}

// ShellQuote 以 POSIX 单引号安全转义 shell 参数。
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// RandomHex 生成指定字节数的密码学安全随机十六进制字符串。
func RandomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// AnyToInt64 将 JSON 反序列化得到的数值字段安全转换为 int64。
func AnyToInt64(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case int64:
		return x
	case int:
		return int64(x)
	case json.Number:
		n, _ := x.Int64()
		return n
	default:
		return 0
	}
}

// FirstErr 优先返回显式 error，其次从沙箱命令执行结果中提取非空错误文本。
func FirstErr(err error, res *sandbox.ExecResult) error {
	if err != nil {
		return err
	}
	if res != nil {
		if msg := strings.TrimSpace(res.Stderr); msg != "" {
			return errors.New(TruncateText(msg, 300))
		}
		if msg := strings.TrimSpace(res.Stdout); msg != "" {
			return errors.New(TruncateText(msg, 300))
		}
		return fmt.Errorf("exit code %d", res.ExitCode)
	}
	return errors.New("unknown error")
}

// TruncateText 按 Unicode 字符数截断日志或错误片段。
func TruncateText(s string, maxLen int) string {
	trimmed := strings.TrimSpace(s)
	runes := []rune(trimmed)
	if len(runes) <= maxLen {
		return trimmed
	}
	return string(runes[:maxLen]) + "..."
}
