package executor

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"log/slog"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/axpace/axpace/internal/config"
)

// CLI runs a native coding agent CLI (`claude` or `codex`) directly inside a Space's folder
// for each incoming request, persisting CLI session IDs so follow-up turns resume the same
// Agent session cleanly. No external ACP adapter or PTY is needed.
type CLI struct {
	space     config.Space
	bin       string
	socket    string
	axpaceBin string
	sessions  SessionStore
	workSpace *WorkSpace
	isolation *config.Isolation
	filesDir  string
	turn      func(context.Context, *a2asrv.ExecutorContext) func()
	log       *slog.Logger

	mu       sync.Mutex
	cancels  map[a2a.TaskID]context.CancelFunc
	ctxLocks map[string]*sync.Mutex
	stopCh   chan struct{}
	stopOnce sync.Once
}

var _ a2asrv.AgentExecutor = (*CLI)(nil)

// NewCLI builds a native CLI executor for a claude or codex space.
func NewCLI(space config.Space, d Deps) (*CLI, error) {
	if space.Runner != config.RunnerClaude && space.Runner != config.RunnerCodex {
		return nil, fmt.Errorf("CLI 러너는 claude 또는 codex만 지원합니다: %s", space.Runner)
	}
	bin := space.Bin
	if bin == "" {
		bin = space.Runner
	}
	if space.Cwd != "" && d.WorkSpace == nil {
		if fi, err := os.Stat(space.Cwd); err != nil || !fi.IsDir() {
			return nil, fmt.Errorf("스페이스 폴더 %q가 없습니다", space.Cwd)
		}
	}
	log := d.Logger
	if log == nil {
		log = slog.Default()
	}
	return &CLI{
		space:     space,
		bin:       bin,
		socket:    d.Socket,
		axpaceBin: d.AxpaceBin,
		sessions:  d.Sessions,
		workSpace: d.WorkSpace,
		isolation: d.Isolation.Clone(),
		filesDir:  d.FilesDir,
		turn:      d.Turn,
		log:       log,
		cancels:   map[a2a.TaskID]context.CancelFunc{},
		ctxLocks:  map[string]*sync.Mutex{},
		stopCh:    make(chan struct{}),
	}, nil
}

// Execute implements a2asrv.AgentExecutor.
func (c *CLI) Execute(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		if ec.StoredTask == nil {
			if !yield(a2a.NewSubmittedTask(ec, ec.Message), nil) {
				return
			}
		}
		if !yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateWorking, nil), nil) {
			return
		}
		fail := func(msg string) {
			m := a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart(msg))
			yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateFailed, m), nil)
		}

		// Serialize turns belonging to the same conversation so --resume never races.
		unlock := c.lockContext(ec.ContextID)
		defer unlock()

		runCtx, cancel := context.WithCancel(ctx)
		c.mu.Lock()
		select {
		case <-c.stopCh:
			c.mu.Unlock()
			cancel()
			return
		default:
		}
		c.cancels[ec.TaskID] = cancel
		c.mu.Unlock()
		defer func() {
			cancel()
			c.mu.Lock()
			delete(c.cancels, ec.TaskID)
			c.mu.Unlock()
		}()

		var endTurn func()
		if c.turn != nil {
			endTurn = c.turn(runCtx, ec)
			defer endTurn()
		}

		from := metaString(ec.Message, MetaFrom)
		remote := isRemoteSender(from)
		workDir := c.space.Cwd
		if remote && c.workSpace != nil {
			dir, err := c.workSpace.Dir(ec.ContextID)
			if err != nil {
				fail("작업 폴더를 만들지 못했습니다: " + err.Error())
				return
			}
			workDir = dir
		}
		if workDir == "" {
			if wd, err := os.Getwd(); err == nil {
				workDir = wd
			}
		}

		prompt := TextOf(ec.Message)
		if files := c.extractFiles(ec, remote, workDir); len(files) > 0 {
			prompt += "\n\n[첨부 파일]\n"
			for _, f := range files {
				prompt += "- " + c.displayPath(remote, workDir, f) + "\n"
			}
		}

		var sessionID string
		ephemeralIsolation := remote && c.isolationMode() != config.IsolationProcess
		if !ephemeralIsolation && c.sessions != nil && ec.ContextID != "" {
			if sid, ok, err := c.sessions.Get(runCtx, ec.ContextID); err == nil && ok {
				sessionID = sid
			}
		}

		var (
			result    string
			newSessID string
			err       error
		)
		switch c.space.Runner {
		case config.RunnerClaude:
			result, newSessID, err = c.runClaude(runCtx, ec, workDir, remote, sessionID, prompt)
		case config.RunnerCodex:
			result, newSessID, err = c.runCodex(runCtx, ec, workDir, remote, sessionID, prompt)
		default:
			err = fmt.Errorf("지원하지 않는 러너: %s", c.space.Runner)
		}

		if runCtx.Err() != nil {
			// Canceled by Cancel() or hub shutdown; Cancel() emits TaskStateCanceled.
			return
		}
		if !ephemeralIsolation && newSessID != "" && c.sessions != nil && ec.ContextID != "" {
			if serr := c.sessions.Put(context.WithoutCancel(ctx), ec.ContextID, newSessID); serr != nil {
				c.log.Warn("세션 ID 저장 실패", "space", c.space.Name, "err", serr)
			}
		}
		if err != nil {
			fail(err.Error())
			return
		}

		if result != "" {
			art := a2a.NewArtifactEvent(ec, a2a.NewTextPart(result))
			art.Artifact.Name = "reply"
			art.LastChunk = true
			if !yield(art, nil) {
				return
			}
		}
		var doneMsg *a2a.Message
		if result != "" {
			doneMsg = a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart(result))
		}
		yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCompleted, doneMsg), nil)
	}
}

// Cancel implements a2asrv.AgentExecutor: stops the running CLI subprocess and emits canceled.
func (c *CLI) Cancel(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	c.mu.Lock()
	cancel := c.cancels[ec.TaskID]
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return func(yield func(a2a.Event, error) bool) {
		yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCanceled, nil), nil)
	}
}

// Shutdown cancels all running agent subprocesses when the hub stops or the space is removed.
func (c *CLI) Shutdown(context.Context) error {
	c.stopOnce.Do(func() {
		c.mu.Lock()
		close(c.stopCh)
		for _, fn := range c.cancels {
			fn()
		}
		c.mu.Unlock()
	})
	return nil
}

func (c *CLI) runClaude(ctx context.Context, ec *a2asrv.ExecutorContext, workDir string, remote bool, sessionID, prompt string) (result, newSession string, err error) {
	args := []string{"-p", "--output-format", "json"}
	if sessionID != "" {
		args = append(args, "--resume", sessionID)
	}
	if c.space.Model != "" {
		args = append(args, "--model", c.space.Model)
	}
	if remote {
		// Isolate external peer requests: no shell/network tools, no MCP servers, confined to workDir.
		args = append(args, "--restricted", "--strict-mcp-config", "--permission-mode", "acceptEdits", "--permission-prompts", "none")
	} else {
		if c.axpaceBin != "" && c.socket != "" {
			cfgJSON, merr := buildClaudeMCPConfig(c.axpaceBin, c.socket, c.space.Name, ec.ContextID)
			if merr == nil {
				args = append(args, "--mcp-config", cfgJSON, "--allowedTools", "mcp__axpace__*")
			}
		}
	}

	stdout, stderr, runErr := c.execCLI(ctx, ec.TaskID, workDir, remote, ec.ContextID, args, prompt)
	parsed, ok := parseClaudeJSON(stdout)
	if ok {
		newSession = parsed.SessionID
		result = parsed.Result
		if parsed.IsError {
			if result == "" {
				result = strings.TrimSpace(stderr)
			}
			if result == "" {
				result = "claude 실행 오류"
			}
			return "", newSession, errors.New(result)
		}
		if runErr == nil {
			return result, newSession, nil
		}
	}
	if runErr != nil {
		return "", newSession, cliError("claude", runErr, stdout, stderr)
	}
	return strings.TrimSpace(stdout), newSession, nil
}

func (c *CLI) runCodex(ctx context.Context, ec *a2asrv.ExecutorContext, workDir string, remote bool, sessionID, prompt string) (result, newSession string, err error) {
	var (
		hostOutFile string
		execOutFile string
		execWorkDir = workDir
	)
	if c.usesContainerPaths(remote) {
		execWorkDir = ContainerWorkDir
	}
	if remote && c.isolationMode() != config.IsolationProcess {
		// Keep codex's -o output inside workDir so sandbox/container mounts can write to it
		// without exposing host temp directories (and outside out/ so it is not sent as an artifact).
		tmp, err := os.CreateTemp(workDir, ".axpace-codex-out-*.txt")
		if err != nil {
			return "", "", err
		}
		hostOutFile = tmp.Name()
		tmp.Close()
		execOutFile = c.displayPath(remote, workDir, hostOutFile)
	} else {
		tmp, err := os.CreateTemp("", "axpace-codex-*.txt")
		if err != nil {
			return "", "", err
		}
		hostOutFile = tmp.Name()
		tmp.Close()
		execOutFile = hostOutFile
	}
	defer os.Remove(hostOutFile)

	var args []string
	sandboxMode := "workspace-write"
	if remote && c.isolationMode() != config.IsolationProcess {
		// Outer container/OS sandbox confines filesystem & network; nested codex Seatbelt/bwrap fails inside it.
		sandboxMode = "danger-full-access"
	}
	if sessionID == "" {
		args = []string{"exec", "--json", "--skip-git-repo-check", "--cd", execWorkDir, "-o", execOutFile, "--sandbox", sandboxMode}
		if c.space.Model != "" {
			args = append(args, "--model", c.space.Model)
		}
		if remote {
			args = append(args, "--ignore-user-config")
		}
		args = append(args, "-")
	} else {
		args = []string{"exec", "resume", "--json", "--skip-git-repo-check", "-o", execOutFile}
		if c.space.Model != "" {
			args = append(args, "--model", c.space.Model)
		}
		if remote {
			args = append(args, "--ignore-user-config")
		}
		args = append(args, sessionID, "-")
	}

	stdout, stderr, runErr := c.execCLI(ctx, ec.TaskID, workDir, remote, ec.ContextID, args, prompt)
	tid, fallbackMsg := parseCodexJSONL(stdout)
	if tid != "" {
		newSession = tid
	} else {
		newSession = sessionID
	}
	var outBytes []byte
	var readOutErr error
	if remote && c.isolationMode() != config.IsolationProcess {
		outBytes, readOutErr = readRegularFileInRoot(workDir, filepath.Base(hostOutFile), 4<<20)
	} else {
		outBytes, readOutErr = readLimitedFile(hostOutFile, 4<<20)
	}
	if readOutErr == nil && strings.TrimSpace(string(outBytes)) != "" {
		result = strings.TrimSpace(string(outBytes))
	} else if fallbackMsg != "" {
		result = fallbackMsg
	} else {
		result = strings.TrimSpace(stdout)
	}
	if runErr != nil {
		return "", newSession, cliError("codex", runErr, result, stderr)
	}
	return result, newSession, nil
}

func (c *CLI) isolationMode() string {
	return c.isolation.EffectiveMode()
}

func (c *CLI) usesContainerPaths(remote bool) bool {
	if !remote {
		return false
	}
	switch c.isolationMode() {
	case config.IsolationContainer:
		return true
	case config.IsolationSandbox:
		return runtime.GOOS == "linux"
	default:
		return false
	}
}

func (c *CLI) displayPath(remote bool, hostWorkDir, hostPath string) string {
	if !c.usesContainerPaths(remote) {
		return hostPath
	}
	rel, err := filepath.Rel(hostWorkDir, hostPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return hostPath
	}
	return path.Join(ContainerWorkDir, filepath.ToSlash(rel))
}

func (c *CLI) execCLI(ctx context.Context, taskID a2a.TaskID, workDir string, remote bool, contextID string, args []string, prompt string) (stdout, stderr string, err error) {
	if remote {
		switch c.isolationMode() {
		case config.IsolationContainer:
			return c.execContainer(ctx, taskID, workDir, args, prompt)
		case config.IsolationSandbox:
			return c.execSandbox(ctx, workDir, args, prompt)
		}
	}
	cmd := exec.CommandContext(ctx, c.bin, args...)
	cmd.Dir = workDir
	cmd.Stdin = strings.NewReader(prompt)
	cmd.Env = c.childEnv(remote, contextID)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err = cmd.Run()
	return outBuf.String(), errBuf.String(), err
}

func (c *CLI) execContainer(ctx context.Context, taskID a2a.TaskID, hostWorkDir string, args []string, prompt string) (stdout, stderr string, err error) {
	if err := config.ValidateIsolation(c.isolation); err != nil {
		return "", "", err
	}
	iso := c.isolation.WithDefaults()
	runtimeBin, err := ResolveContainerRuntime(iso.Runtime)
	if err != nil {
		return "", "", err
	}
	absWork, err := filepath.Abs(hostWorkDir)
	if err != nil {
		return "", "", err
	}
	if strings.ContainsAny(absWork, ":\r\n") {
		return "", "", fmt.Errorf("컨테이너 마운트 경로에 사용할 수 없는 문자가 포함되어 있습니다: %q", absWork)
	}
	containerName := ContainerName(taskID)
	// Always invoke the runner name ("claude"/"codex") inside the container so a host-specific
	// --bin path (e.g. macOS Homebrew) does not break Linux container execution.
	containerArgs := BuildContainerArgsForRuntime(runtimeBin, containerName, absWork, iso, os.LookupEnv, c.space.Runner, args)
	runtimeEnv := ContainerHostEnv(iso, os.LookupEnv)
	cleanupContainer := func() {
		killCtx, killCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer killCancel()
		kcmd := exec.CommandContext(killCtx, runtimeBin, "rm", "-f", containerName)
		kcmd.Env = runtimeEnv
		_ = kcmd.Run()
	}
	cmd := exec.CommandContext(ctx, runtimeBin, containerArgs...)
	cmd.Stdin = strings.NewReader(prompt)
	cmd.Env = runtimeEnv
	cmd.Cancel = func() error {
		cleanupContainer()
		if cmd.Process != nil {
			if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
				return err
			}
		}
		return nil
	}
	cmd.WaitDelay = 2 * time.Second
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err = cmd.Run()
	if ctx.Err() != nil {
		cleanupContainer()
	}
	return outBuf.String(), errBuf.String(), err
}

func (c *CLI) execSandbox(ctx context.Context, hostWorkDir string, args []string, prompt string) (stdout, stderr string, err error) {
	if err := config.ValidateIsolation(c.isolation); err != nil {
		return "", "", err
	}
	iso := c.isolation.WithDefaults()
	allowNetwork := iso.Network == "bridge"
	absWork, err := filepath.Abs(hostWorkDir)
	if err != nil {
		return "", "", err
	}
	tmpDir, err := os.MkdirTemp("", "axpace-sb-tmp-*")
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(tmpDir)
	homeDir := filepath.Join(tmpDir, "home")
	if err := os.Mkdir(homeDir, 0o700); err != nil {
		return "", "", err
	}

	var (
		cmd *exec.Cmd
		env []string
	)
	switch runtime.GOOS {
	case "darwin":
		sbBin, lerr := exec.LookPath("sandbox-exec")
		if lerr != nil {
			return "", "", fmt.Errorf("macOS sandbox-exec를 찾을 수 없습니다 (대신 container 모드를 사용하세요): %v", lerr)
		}
		profile := BuildSeatbeltProfile(absWork, tmpDir, allowNetwork, sandboxBinReadDirs(c.bin)...)
		pf, perr := os.CreateTemp("", "axpace-sb-*.sb")
		if perr != nil {
			return "", "", perr
		}
		profilePath := pf.Name()
		if _, werr := pf.WriteString(profile); werr != nil {
			pf.Close()
			os.Remove(profilePath)
			return "", "", werr
		}
		pf.Close()
		defer os.Remove(profilePath)

		sbArgs := append([]string{"-f", profilePath, c.bin}, args...)
		cmd = exec.CommandContext(ctx, sbBin, sbArgs...)
		cmd.Dir = absWork
		env = SandboxHostEnv(iso, resolveSandboxPath(homeDir), resolveSandboxPath(tmpDir), os.LookupEnv)
	case "linux":
		bwrapBin, lerr := exec.LookPath("bwrap")
		if lerr != nil {
			return "", "", fmt.Errorf("Linux bubblewrap(bwrap)을 찾을 수 없습니다 (설치하거나 container 모드를 사용하세요): %v", lerr)
		}
		env = SandboxHostEnv(iso, "/tmp/home", "/tmp", os.LookupEnv)
		bwrapArgs := BuildBwrapArgs(absWork, tmpDir, allowNetwork, env, c.bin, args, sandboxBinReadDirs(c.bin)...)
		cmd = exec.CommandContext(ctx, bwrapBin, bwrapArgs...)
	default:
		return "", "", fmt.Errorf("현재 OS(%s)에서는 sandbox 격리 모드를 지원하지 않습니다 (container 모드를 사용하세요)", runtime.GOOS)
	}
	setProcessGroup(cmd)
	cmd.Stdin = strings.NewReader(prompt)
	cmd.Env = env
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err = cmd.Run()
	return outBuf.String(), errBuf.String(), err
}

func readRegularFileInRoot(dir, name string, limit int64) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	fi, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("일반 파일이 아닙니다: %s", name)
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit))
}

func readLimitedFile(p string, limit int64) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit))
}

func (c *CLI) childEnv(remote bool, contextID string) []string {
	base := os.Environ()
	out := make([]string, 0, len(base)+4)
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if remote && strings.HasPrefix(k, "AXPACE_") {
			continue
		}
		switch k {
		case EnvSocket, EnvSpace, EnvAgent, EnvContext:
			continue
		}
		out = append(out, kv)
	}
	if !remote {
		if c.socket != "" {
			out = append(out, EnvSocket+"="+c.socket)
		}
		out = append(out, EnvSpace+"="+c.space.Name, EnvAgent+"="+c.space.Name)
		if contextID != "" {
			out = append(out, EnvContext+"="+contextID)
		}
	}
	return out
}

func (c *CLI) extractFiles(ec *a2asrv.ExecutorContext, remote bool, workDir string) []string {
	if ec.Message == nil {
		return nil
	}
	var out []string
	for i, p := range ec.Message.Parts {
		raw, ok := p.Content.(a2a.Raw)
		if !ok {
			continue
		}
		var (
			savedPath string
			err       error
		)
		if remote && workDir != "" {
			savedPath, err = SaveRawFileInRoot(workDir, "in", i, p, raw)
		} else if c.filesDir != "" {
			inDir := filepath.Join(c.filesDir, "in", SafeName(string(ec.TaskID)))
			savedPath, err = saveRawFile(inDir, i, p, raw)
		} else {
			continue
		}
		if err != nil {
			c.log.Warn("첨부 파일 저장 실패", "task", ec.TaskID, "err", err)
			continue
		}
		out = append(out, savedPath)
	}
	return out
}

func (c *CLI) lockContext(contextID string) func() {
	if contextID == "" {
		return func() {}
	}
	c.mu.Lock()
	mu := c.ctxLocks[contextID]
	if mu == nil {
		mu = &sync.Mutex{}
		c.ctxLocks[contextID] = mu
	}
	c.mu.Unlock()
	mu.Lock()
	return mu.Unlock
}

// buildClaudeMCPConfig produces the JSON string passed to `claude --mcp-config` so an agent
// session inside a space can call other spaces via the Axpace MCP server.
func buildClaudeMCPConfig(bin, socket, space, contextID string) (string, error) {
	cfg := map[string]any{
		"mcpServers": map[string]any{
			"axpace": map[string]any{
				"command": bin,
				"args":    []string{"mcp", "--as", space},
				"env": map[string]string{
					EnvSocket:  socket,
					EnvSpace:   space,
					EnvAgent:   space,
					EnvContext: contextID,
				},
			},
		},
	}
	b, err := json.Marshal(cfg)
	return string(b), err
}

type claudeOutput struct {
	SessionID string `json:"session_id"`
	Result    string `json:"result"`
	IsError   bool   `json:"is_error"`
}

func parseClaudeJSON(stdout string) (claudeOutput, bool) {
	s := strings.TrimSpace(stdout)
	if s == "" {
		return claudeOutput{}, false
	}
	var one claudeOutput
	if json.Unmarshal([]byte(s), &one) == nil && (one.SessionID != "" || one.Result != "" || one.IsError) {
		return one, true
	}
	// If stdout contains multiple JSON lines, look for the last result object.
	var last claudeOutput
	found := false
	sc := bufio.NewScanner(strings.NewReader(s))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var item claudeOutput
		if json.Unmarshal([]byte(line), &item) == nil && (item.SessionID != "" || item.Result != "" || item.IsError) {
			last = item
			found = true
		}
	}
	return last, found
}

func parseCodexJSONL(stdout string) (threadID, lastMessage string) {
	sc := bufio.NewScanner(strings.NewReader(stdout))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var ev struct {
			Type      string `json:"type"`
			ThreadID  string `json:"thread_id"`
			SessionID string `json:"session_id"`
			Item      struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"item"`
		}
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		if ev.ThreadID != "" {
			threadID = ev.ThreadID
		} else if ev.SessionID != "" && threadID == "" {
			threadID = ev.SessionID
		}
		if ev.Item.Text != "" && (ev.Item.Type == "agent_message" || ev.Item.Type == "message") {
			lastMessage = ev.Item.Text
		}
	}
	return threadID, lastMessage
}

func cliError(runner string, runErr error, stdout, stderr string) error {
	var execErr *exec.Error
	if errors.As(runErr, &execErr) {
		return fmt.Errorf("%s CLI를 찾을 수 없습니다 (PATH에 설치되어 있는지 확인하세요): %w", runner, runErr)
	}
	detail := strings.TrimSpace(stderr)
	if detail == "" {
		detail = strings.TrimSpace(stdout)
	}
	if len(detail) > 400 {
		detail = detail[:400] + "…"
	}
	if detail != "" {
		return fmt.Errorf("%s 실행 실패 (%v): %s", runner, runErr, detail)
	}
	return fmt.Errorf("%s 실행 실패: %w", runner, runErr)
}
