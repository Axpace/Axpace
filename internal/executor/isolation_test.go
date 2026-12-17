package executor

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/axpace/axpace/internal/config"
)

func TestValidateIsolation(t *testing.T) {
	var nilIso *config.Isolation
	if nilIso.EffectiveMode() != config.IsolationProcess {
		t.Fatalf("nil EffectiveMode = %q, want process", nilIso.EffectiveMode())
	}
	if err := config.ValidateIsolation(nil); err != nil {
		t.Fatalf("nil should be valid: %v", err)
	}

	valid := []*config.Isolation{
		{},
		{Mode: config.IsolationProcess},
		{Mode: config.IsolationSandbox},
		{Mode: config.IsolationSandbox, Network: "none"},
		{Mode: config.IsolationSandbox, Network: "bridge"},
		{Mode: config.IsolationContainer, Image: "axpace-sandbox:latest"},
		{Mode: config.IsolationContainer, Runtime: "docker", Image: "ghcr.io/axpace/sandbox:v1", Network: "bridge", Memory: "4g", CPUs: "1.5", PIDsLimit: 128, PassEnv: []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY"}},
		{Mode: config.IsolationContainer, Runtime: "podman", Image: "axpace-sandbox:latest", Network: "none"},
	}
	for i, iso := range valid {
		if err := config.ValidateIsolation(iso); err != nil {
			t.Errorf("valid[%d] (%+v) rejected: %v", i, iso, err)
		}
	}

	invalid := []struct {
		name string
		iso  *config.Isolation
	}{
		{"bad mode", &config.Isolation{Mode: "vm"}},
		{"bad network", &config.Isolation{Mode: config.IsolationSandbox, Network: "host"}},
		{"bad runtime", &config.Isolation{Mode: config.IsolationContainer, Runtime: "runc", Image: "img:1"}},
		{"missing image", &config.Isolation{Mode: config.IsolationContainer}},
		{"negative pids", &config.Isolation{Mode: config.IsolationContainer, Image: "img:1", PIDsLimit: -1}},
		{"flag-like image", &config.Isolation{Mode: config.IsolationContainer, Image: "--privileged"}},
		{"space in memory", &config.Isolation{Mode: config.IsolationContainer, Image: "img:1", Memory: "1g --privileged"}},
		{"zero memory", &config.Isolation{Mode: config.IsolationContainer, Image: "img:1", Memory: "0"}},
		{"bad memory unit", &config.Isolation{Mode: config.IsolationContainer, Image: "img:1", Memory: "abc"}},
		{"zero cpus", &config.Isolation{Mode: config.IsolationContainer, Image: "img:1", CPUs: "0"}},
		{"flag-like cpus", &config.Isolation{Mode: config.IsolationContainer, Image: "img:1", CPUs: "-2"}},
		{"inf cpus", &config.Isolation{Mode: config.IsolationContainer, Image: "img:1", CPUs: "Inf"}},
		{"invalid env name", &config.Isolation{Mode: config.IsolationContainer, Image: "img:1", PassEnv: []string{"FOO=BAR"}}},
		{"axpace env blocked", &config.Isolation{Mode: config.IsolationContainer, Image: "img:1", PassEnv: []string{"AXPACE_SOCKET"}}},
	}
	for _, tc := range invalid {
		if err := config.ValidateIsolation(tc.iso); err == nil {
			t.Errorf("%s (%+v) unexpectedly accepted", tc.name, tc.iso)
		}
	}

	defs := (config.Isolation{}).WithDefaults()
	if defs.Mode != config.IsolationProcess || defs.Network != "none" || defs.Memory != "2g" || defs.CPUs != "2" || defs.PIDsLimit != 256 || !defs.IsReadOnly() {
		t.Fatalf("unexpected defaults: %+v", defs)
	}
	cp := defs.Clone()
	*cp.ReadOnly = false
	if !*defs.ReadOnly {
		t.Fatal("Clone shared ReadOnly pointer")
	}
}

func TestBuildContainerArgsAndHostEnv(t *testing.T) {
	hostEnv := map[string]string{
		"PATH":                  "/usr/bin:/bin",
		"DOCKER_HOST":           "unix:///var/run/docker.sock",
		"ANTHROPIC_API_KEY":     "sk-secret-value",
		"AWS_SECRET_ACCESS_KEY": "aws-super-secret",
		"AXPACE_SOCKET":         "/tmp/axpace.sock",
	}
	lookup := func(k string) (string, bool) {
		v, ok := hostEnv[k]
		return v, ok
	}

	iso := config.Isolation{
		Mode:    config.IsolationContainer,
		Image:   "axpace-sandbox:latest",
		PassEnv: []string{"ANTHROPIC_API_KEY", "UNSET_VAR", "AXPACE_SOCKET", "ANTHROPIC_API_KEY"},
	}
	args := BuildContainerArgsForRuntime("docker", "axpace-task-1", "/host/work/ctx", iso, lookup, "claude", []string{"-p", "--restricted"})
	joined := strings.Join(args, " ")

	for _, want := range []string{
		"run --rm -i",
		"--name axpace-task-1",
		"--network none",
		"--read-only",
		"--tmpfs /tmp:rw,noexec,nosuid,mode=1777,size=512m",
		"--cap-drop ALL",
		"--security-opt no-new-privileges:true",
		"--pids-limit 256",
		"--memory 2g",
		"--cpus 2",
		"--workdir /workspace",
		"-v /host/work/ctx:/workspace:rw",
		"-e ANTHROPIC_API_KEY",
		"axpace-sandbox:latest claude -p --restricted",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("container args missing %q:\n  %s", want, joined)
		}
	}
	// Secret values must not appear in argv; unset or forbidden vars must be omitted.
	for _, forbid := range []string{"sk-secret-value", "AWS_SECRET_ACCESS_KEY", "aws-super-secret", "AXPACE_SOCKET", "UNSET_VAR"} {
		if strings.Contains(joined, forbid) {
			t.Errorf("container args leaked/included %q:\n  %s", forbid, joined)
		}
	}
	if strings.Count(joined, "-e ANTHROPIC_API_KEY") != 1 {
		t.Errorf("duplicate -e flag in %s", joined)
	}

	env := ContainerHostEnv(iso, lookup)
	envJoined := strings.Join(env, "\n")
	for _, want := range []string{
		"PATH=/usr/bin:/bin",
		"DOCKER_HOST=unix:///var/run/docker.sock",
		"ANTHROPIC_API_KEY=sk-secret-value",
	} {
		if !slices.Contains(env, want) {
			t.Errorf("ContainerHostEnv missing %q:\n%s", want, envJoined)
		}
	}
	for _, forbid := range []string{"AWS_SECRET_ACCESS_KEY", "aws-super-secret", "AXPACE_SOCKET"} {
		if strings.Contains(envJoined, forbid) {
			t.Errorf("ContainerHostEnv leaked %q:\n%s", forbid, envJoined)
		}
	}

	// Custom ReadOnly=false and bridge network.
	ro := false
	iso2 := config.Isolation{
		Mode:      config.IsolationContainer,
		Image:     "img:2",
		Network:   "bridge",
		Memory:    "4g",
		CPUs:      "1.5",
		PIDsLimit: 64,
		ReadOnly:  &ro,
	}
	args2 := BuildContainerArgsForRuntime("docker", "axpace-t2", "/w", iso2, lookup, "codex", []string{"exec"})
	if slices.Contains(args2, "--read-only") {
		t.Errorf("expected --read-only to be omitted when ReadOnly=false: %v", args2)
	}
	joined2 := strings.Join(args2, " ")
	for _, want := range []string{"--network bridge", "--memory 4g", "--cpus 1.5", "--pids-limit 64"} {
		if !strings.Contains(joined2, want) {
			t.Errorf("args2 missing %q: %s", want, joined2)
		}
	}
}

func TestBuildSeatbeltProfile(t *testing.T) {
	profNoNet := BuildSeatbeltProfile("/tmp/axp work/\"a\"", "/tmp/axp-tmp", false, "/custom/bin")
	for _, want := range []string{
		"(version 1)",
		"(deny default)",
		`"/tmp/axp work/\"a\""`,
		`"/tmp/axp-tmp"`,
		`"/custom/bin"`,
	} {
		if !strings.Contains(profNoNet, want) {
			t.Errorf("seatbelt profile missing %q:\n%s", want, profNoNet)
		}
	}
	if strings.Contains(profNoNet, "network-outbound") || strings.Contains(profNoNet, "network-inbound") {
		t.Errorf("seatbelt profile allowed network when allowNetwork=false:\n%s", profNoNet)
	}
	for _, forbid := range []string{`"/Library"`, `"/dev"`, `"/dev/tty"`, `(target self)`} {
		if strings.Contains(profNoNet, forbid) {
			t.Errorf("seatbelt profile contains overly broad rule %s:\n%s", forbid, profNoNet)
		}
	}

	profNet := BuildSeatbeltProfile("/tmp/w", "/tmp/t", true)
	for _, want := range []string{
		"(system-network)",
		"(allow network-outbound (remote ip))",
		`(deny network-outbound (remote ip "localhost:*"))`,
		`(allow network-outbound (remote unix-socket (literal "/private/var/run/mDNSResponder")))`,
	} {
		if !strings.Contains(profNet, want) {
			t.Errorf("seatbelt profile missing %q when allowNetwork=true:\n%s", want, profNet)
		}
	}
	if strings.Contains(profNet, "(allow network-inbound)") || strings.Contains(profNet, "(allow system-socket)") {
		t.Errorf("seatbelt profile unexpectedly allows inbound or raw system-socket:\n%s", profNet)
	}
}

func TestBuildBwrapArgs(t *testing.T) {
	noNet := BuildBwrapArgs("/host/w", "/host/t", false, []string{"HOME=/tmp/home", "TMPDIR=/tmp"}, "/opt/claude/bin/claude", []string{"-p"}, "/opt/claude/bin", "/usr/bin")
	joined := strings.Join(noNet, " ")
	for _, want := range []string{
		"--new-session",
		"--unshare-pid",
		"--unshare-ipc",
		"--unshare-uts",
		"--unshare-user-try",
		"--unshare-net",
		"--die-with-parent",
		"--cap-drop ALL",
		"--clearenv",
		"--ro-bind-try /etc/resolv.conf /etc/resolv.conf",
		"--ro-bind-try /opt/claude/bin /opt/claude/bin",
		"--setenv HOME /tmp/home",
		"--setenv TMPDIR /tmp",
		"--bind /host/w /workspace",
		"--bind /host/t /tmp",
		"--chdir /workspace",
		"-- /opt/claude/bin/claude -p",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("bwrap args missing %q:\n  %s", want, joined)
		}
	}
	for _, forbid := range []string{"--ro-bind-try /usr/bin", "--ro-bind-try /etc /etc"} {
		if strings.Contains(joined, forbid) {
			t.Errorf("bwrap args should not include %s: %s", forbid, joined)
		}
	}

	withNet := BuildBwrapArgs("/host/w", "/host/t", true, nil, "claude", []string{"-p"})
	if slices.Contains(withNet, "--unshare-net") {
		t.Errorf("bwrap args included --unshare-net when allowNetwork=true: %v", withNet)
	}
}

func TestCLIContainerIsolationClaudeAndOwnerBypass(t *testing.T) {
	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	hostDir := filepath.Join(root, "host")
	ownerCwd := filepath.Join(root, "owner")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(hostDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(ownerCwd, 0o700); err != nil {
		t.Fatal(err)
	}

	dockerMarker := filepath.Join(root, "docker-called")
	writeFakeScript(t, binDir, "docker", `
echo "called" >> `+dockerMarker+`
prompt=$(cat | tr '\n' ' ')
safe_args=$(printf '%s' "$*" | tr '"' "'")
printf '{"session_id":"c-sess-1","result":"DOCKER args=[%s] prompt=[%s] api=[%s] secret=[%s] sock=[%s]","is_error":false}\n' \
  "$safe_args" "$prompt" "$ANTHROPIC_API_KEY" "$SUPER_SECRET" "$AXPACE_SOCKET"
`)
	fakeClaude := writeFakeScript(t, hostDir, "fake-claude", `
prompt=$(cat)
printf '{"session_id":"o-sess-1","result":"OWNER cwd=%s sock=%s","is_error":false}\n' "$(pwd)" "$AXPACE_SOCKET"
`)

	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ANTHROPIC_API_KEY", "sk-allowed-123")
	t.Setenv("SUPER_SECRET", "must-not-leak")
	t.Setenv("AXPACE_SOCKET", "/tmp/host-axpace.sock")

	ws := &WorkSpace{Root: filepath.Join(root, "work")}
	execCLI, err := NewCLI(config.Space{Name: "art", Runner: config.RunnerClaude, Cwd: ownerCwd, Bin: fakeClaude}, Deps{
		Socket:    "/tmp/host-axpace.sock",
		WorkSpace: ws,
		Sessions:  &memSessions{},
		Isolation: &config.Isolation{
			Mode:    config.IsolationContainer,
			Runtime: "docker",
			Image:   "axpace-sandbox:test",
			PassEnv: []string{"ANTHROPIC_API_KEY"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Owner request bypasses container isolation completely and runs fake-claude directly.
	ownerMsg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("로컬 요청"))
	ownerMsg.SetMeta(MetaFrom, "local:me")
	ownerTask := runCLITask(t, execCLI, "t-owner", "ctx-owner", ownerMsg)
	if ownerTask.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("owner task = %s: %s", ownerTask.Status.State, ResultText(ownerTask))
	}
	if !strings.Contains(ResultText(ownerTask), "OWNER cwd=") {
		t.Fatalf("owner task did not run directly: %q", ResultText(ownerTask))
	}
	if _, err := os.Stat(dockerMarker); !os.IsNotExist(err) {
		t.Fatal("owner request should not invoke docker")
	}

	// 2. Remote request runs inside docker with rewritten attachment path and filtered env.
	att := a2a.NewRawPart([]byte("hello attachment"))
	att.Filename = "ref.txt"
	att.MediaType = "text/plain"
	remMsg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("분석해줘"), att)
	remMsg.SetMeta(MetaFrom, "hub:stranger")
	remTask := runCLITask(t, execCLI, "t-rem-1", "ctx-rem-1", remMsg)
	if remTask.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("remote task = %s: %s", remTask.Status.State, ResultText(remTask))
	}
	got := ResultText(remTask)
	for _, want := range []string{
		"DOCKER args=[run --rm -i --name axpace-t-rem-1-",
		"--network none",
		"--read-only",
		"--cap-drop ALL",
		"--security-opt no-new-privileges:true",
		"-e ANTHROPIC_API_KEY",
		"axpace-sandbox:test claude -p",
		"--restricted",
		"/workspace/in/",
		"ref.txt",
		"api=[sk-allowed-123]",
		"secret=[]",
		"sock=[]",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("remote container result missing %q:\n  %s", want, got)
		}
	}
	if strings.Contains(got, filepath.Join(root, "work", "ctx-rem-1", "in")) {
		t.Errorf("attachment host path was not rewritten to /workspace:\n  %s", got)
	}
}

func TestCLIContainerIsolationCodexOutFileAndCleanup(t *testing.T) {
	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}

	writeFakeScript(t, binDir, "docker", `
host_work=""
out_path=""
cd_path=""
prev=""
for a in "$@"; do
  case "$prev" in
    -v) host_work="${a%%:/workspace:rw}" ;;
    -o) out_path="$a" ;;
    --cd) cd_path="$a" ;;
  esac
  prev="$a"
done
cat >/dev/null
echo '{"type":"thread.started","thread_id":"codex-c-1"}'
case "$out_path" in
  /workspace/.axpace-codex-out-*)
    base="${out_path#/workspace/}"
    printf 'codex-in-container cd=%s out=%s' "$cd_path" "$out_path" > "$host_work/$base"
    ;;
  *)
    echo "unexpected out_path: $out_path" >&2
    exit 2
    ;;
esac
`)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	ws := &WorkSpace{Root: filepath.Join(root, "work")}
	execCLI, err := NewCLI(config.Space{Name: "coder", Runner: config.RunnerCodex, Cwd: root}, Deps{
		WorkSpace: ws,
		Sessions:  &memSessions{},
		Isolation: &config.Isolation{
			Mode:  config.IsolationContainer,
			Image: "axpace-codex:test",
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("코드 확인해줘"))
	msg.SetMeta(MetaFrom, "hub:peer1")
	task := runCLITask(t, execCLI, "t-codex-1", "ctx-codex-1", msg)
	if task.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("codex task = %s: %s", task.Status.State, ResultText(task))
	}
	got := ResultText(task)
	if !strings.Contains(got, "codex-in-container cd=/workspace out=/workspace/.axpace-codex-out-") {
		t.Fatalf("unexpected codex output: %q", got)
	}

	workDir := filepath.Join(ws.Root, "ctx-codex-1")
	matches, err := filepath.Glob(filepath.Join(workDir, ".axpace-codex-out-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("codex temp output file was not cleaned up: %v", matches)
	}
}

func TestCLIContainerIsolationCancelKillsContainer(t *testing.T) {
	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	started := filepath.Join(root, "started")
	killed := filepath.Join(root, "killed")
	writeFakeScript(t, binDir, "docker", `
if [ "$1" = "rm" ] && [ "$2" = "-f" ]; then
  echo "$3" > `+killed+`
  exit 0
fi
echo "started" > `+started+`
exec sleep 30
`)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	execCLI, err := NewCLI(config.Space{Name: "art", Runner: config.RunnerClaude, Cwd: root}, Deps{
		WorkSpace: &WorkSpace{Root: filepath.Join(root, "work")},
		Isolation: &config.Isolation{
			Mode:  config.IsolationContainer,
			Image: "axpace-sandbox:test",
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("오래 걸리는 작업"))
		msg.SetMeta(MetaFrom, "hub:peer1")
		ec := &a2asrv.ExecutorContext{TaskID: "cancel-me-1", ContextID: "ctx-cancel", Message: msg}
		for range execCLI.Execute(ctx, ec) {
		}
	}()

	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("timed out waiting for fake docker run to start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Execute did not exit after cancel")
	}

	b, err := os.ReadFile(killed)
	if err != nil {
		t.Fatalf("expected docker rm -f to be invoked: %v", err)
	}
	if !strings.HasPrefix(strings.TrimSpace(string(b)), "axpace-cancel-me-1-") {
		t.Fatalf("removed container = %q, want prefix axpace-cancel-me-1-", strings.TrimSpace(string(b)))
	}
}

func TestCLIContainerSymlinkCodexOutFileBlocked(t *testing.T) {
	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(root, "host-secret.txt")
	if err := os.WriteFile(secretFile, []byte("TOP-SECRET-KEY"), 0o600); err != nil {
		t.Fatal(err)
	}

	writeFakeScript(t, binDir, "docker", `
host_work=""
out_path=""
prev=""
for a in "$@"; do
  case "$prev" in
    -v) host_work="${a%%:/workspace:rw}" ;;
    -o) out_path="$a" ;;
  esac
  prev="$a"
done
cat >/dev/null
echo '{"type":"thread.started","thread_id":"codex-sym"}'
base="${out_path#/workspace/}"
rm -f "$host_work/$base"
ln -s `+secretFile+` "$host_work/$base"
echo '{"type":"item.completed","item":{"type":"agent_message","text":"fallback"}}'
`)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	ws := &WorkSpace{Root: filepath.Join(root, "work")}
	execCLI, err := NewCLI(config.Space{Name: "coder", Runner: config.RunnerCodex, Cwd: root}, Deps{
		WorkSpace: ws,
		Sessions:  &memSessions{},
		Isolation: &config.Isolation{Mode: config.IsolationContainer, Image: "axpace-codex:test"},
	})
	if err != nil {
		t.Fatal(err)
	}

	msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("코드"))
	msg.SetMeta(MetaFrom, "hub:peer1")
	task := runCLITask(t, execCLI, "t-sym", "ctx-sym", msg)
	got := ResultText(task)
	if strings.Contains(got, "TOP-SECRET-KEY") {
		t.Fatalf("symlink attack leaked host file: %q", got)
	}
	if !strings.Contains(got, "fallback") {
		t.Fatalf("expected JSONL fallback when -o symlink rejected, got %q", got)
	}
}

func TestWorkSpaceAndSaveRawFileSymlinkBlocked(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(root, "outside")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	ws := &WorkSpace{Root: filepath.Join(root, "work")}
	workDir, err := ws.Dir("ctx-sym")
	if err != nil {
		t.Fatal(err)
	}
	// Replace out/ with a symlink to outside; subsequent ws.Dir must reject it.
	if err := os.RemoveAll(filepath.Join(workDir, OutDir)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(workDir, OutDir)); err != nil {
		t.Fatal(err)
	}
	if _, err := ws.Dir("ctx-sym"); err == nil {
		t.Fatal("expected ws.Dir to reject symlink out/")
	}

	// Replace in/ with a symlink to outside; SaveRawFileInRoot must reject it.
	if err := os.Symlink(outside, filepath.Join(workDir, "in")); err != nil {
		t.Fatal(err)
	}
	att := a2a.NewRawPart([]byte("evil"))
	att.Filename = "authorized_keys"
	if _, err := SaveRawFileInRoot(workDir, "in", 0, att, []byte("evil")); err == nil {
		t.Fatal("expected SaveRawFileInRoot to reject symlink in/")
	}
	if _, err := os.Stat(filepath.Join(outside, "authorized_keys")); !os.IsNotExist(err) {
		t.Fatal("SaveRawFileInRoot wrote through symlink outside workDir")
	}
}

func TestSeatbeltBridgeBlocksUnixSocket(t *testing.T) {
	if os.Getenv("AXPACE_TEST_SEATBELT_PROBE") == "1" {
		sock := os.Getenv("PROBE_SOCK")
		if _, err := net.DialTimeout("unix", sock, time.Second); err != nil {
			os.Stdout.WriteString("unix=denied")
			return
		}
		os.Stdout.WriteString("unix=ALLOWED")
		return
	}
	if runtime.GOOS != "darwin" {
		t.Skip("macOS sandbox-exec test")
	}
	if _, err := exec.LookPath("sandbox-exec"); err != nil {
		t.Skip("sandbox-exec not installed")
	}
	if out, err := exec.Command("sandbox-exec", "-p", "(version 1)(allow default)", "/usr/bin/true").CombinedOutput(); err != nil {
		t.Skipf("sandbox-exec unavailable in current environment: %v (%s)", err, strings.TrimSpace(string(out)))
	}

	sockDir, err := os.MkdirTemp("/tmp", "axp-sb-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(sockDir)
	sockPath := filepath.Join(sockDir, "hub.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			c.Close()
		}
	}()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	workDir := t.TempDir()
	tmpDir := t.TempDir()
	profile := BuildSeatbeltProfile(workDir, tmpDir, true, filepath.Dir(exe))
	pf, err := os.CreateTemp("", "axpace-sb-probe-*.sb")
	if err != nil {
		t.Fatal(err)
	}
	profilePath := pf.Name()
	_, _ = pf.WriteString(profile)
	pf.Close()
	defer os.Remove(profilePath)

	cmd := exec.Command("sandbox-exec", "-f", profilePath, exe, "-test.run=^TestSeatbeltBridgeBlocksUnixSocket$")
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + tmpDir,
		"TMPDIR=" + tmpDir,
		"AXPACE_TEST_SEATBELT_PROBE=1",
		"PROBE_SOCK=" + sockPath,
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("sandbox-exec probe failed: %v\noutput: %s\nprofile:\n%s", err, string(out), profile)
	}
	if !strings.Contains(string(out), "unix=denied") || strings.Contains(string(out), "unix=ALLOWED") {
		t.Fatalf("sandbox-exec with allowNetwork=true did not block Unix socket! output=%q\nprofile:\n%s", string(out), profile)
	}
}

func TestCLISandboxIsolationDarwin(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS sandbox-exec test")
	}
	if _, err := exec.LookPath("sandbox-exec"); err != nil {
		t.Skip("sandbox-exec not installed")
	}
	if out, err := exec.Command("sandbox-exec", "-p", "(version 1)(allow default)", "/usr/bin/true").CombinedOutput(); err != nil {
		t.Skipf("sandbox-exec unavailable in current environment: %v (%s)", err, strings.TrimSpace(string(out)))
	}

	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	outsideDir := filepath.Join(root, "outside")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outsideDir, 0o700); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(outsideDir, "secret.txt")
	pwnFile := filepath.Join(outsideDir, "pwned.txt")
	if err := os.WriteFile(secretFile, []byte("TOP-SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}

	fakeClaude := writeFakeScript(t, binDir, "fake-claude", `
cat >/dev/null
work_ok="no"
if echo "ok" > ./in-work.txt 2>/dev/null; then work_ok="yes"; fi
home_ok="no"
if echo "ok" > "$HOME/probe.txt" 2>/dev/null; then home_ok="yes"; fi
read_outside="denied"
if cat `+secretFile+` >/dev/null 2>&1; then read_outside="ALLOWED"; fi
write_outside="denied"
if echo "bad" > `+pwnFile+` 2>/dev/null; then write_outside="ALLOWED"; fi
printf '{"session_id":"sb-1","result":"work=%s home=%s read_out=%s write_out=%s sock=%s secret=%s axhome=%s","is_error":false}\n' \
  "$work_ok" "$home_ok" "$read_outside" "$write_outside" "$AXPACE_SOCKET" "$SUPER_SECRET" "$AXPACE_HOME"
`)

	t.Setenv("AXPACE_SOCKET", "/tmp/secret.sock")
	t.Setenv("AXPACE_HOME", "/tmp/secret-home")
	t.Setenv("SUPER_SECRET", "must-not-leak")
	execCLI, err := NewCLI(config.Space{Name: "art", Runner: config.RunnerClaude, Cwd: outsideDir, Bin: fakeClaude}, Deps{
		WorkSpace: &WorkSpace{Root: filepath.Join(root, "work")},
		Isolation: &config.Isolation{Mode: config.IsolationSandbox, Network: "none"},
	})
	if err != nil {
		t.Fatal(err)
	}

	msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("샌드박스 테스트"))
	msg.SetMeta(MetaFrom, "hub:stranger")
	task := runCLITask(t, execCLI, "t-sb-1", "ctx-sb-1", msg)
	if task.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("sandbox task = %s: %s", task.Status.State, ResultText(task))
	}
	got := ResultText(task)
	want := "work=yes home=yes read_out=denied write_out=denied sock= secret= axhome="
	if got != want {
		t.Fatalf("sandbox result = %q, want %q", got, want)
	}
	if _, err := os.Stat(pwnFile); !os.IsNotExist(err) {
		t.Fatal("sandboxed process wrote outside workDir")
	}
}

func TestCLIContainerMissingRuntimeMessage(t *testing.T) {
	root := t.TempDir()
	emptyBin := filepath.Join(root, "empty")
	if err := os.MkdirAll(emptyBin, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", emptyBin)

	execCLI, err := NewCLI(config.Space{Name: "art", Runner: config.RunnerClaude, Cwd: root}, Deps{
		WorkSpace: &WorkSpace{Root: filepath.Join(root, "work")},
		Isolation: &config.Isolation{Mode: config.IsolationContainer, Image: "axpace-sandbox:test"},
	})
	if err != nil {
		t.Fatal(err)
	}
	msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("안녕"))
	msg.SetMeta(MetaFrom, "hub:peer1")
	task := runCLITask(t, execCLI, "t-noruntime", "ctx-noruntime", msg)
	if task.Status.State != a2a.TaskStateFailed {
		t.Fatalf("expected failed task, got %s", task.Status.State)
	}
	got := ResultText(task)
	if !strings.Contains(got, "컨테이너 런타임") || strings.Contains(got, "claude CLI를 찾을 수 없습니다") {
		t.Fatalf("unexpected error message: %q", got)
	}
}

func runCLITask(t *testing.T, execCLI *CLI, taskID, ctxID string, msg *a2a.Message) *a2a.Task {
	t.Helper()
	ec := &a2asrv.ExecutorContext{TaskID: a2a.TaskID(taskID), ContextID: ctxID, Message: msg}
	var out *a2a.Task
	for ev, err := range execCLI.Execute(context.Background(), ec) {
		if err != nil {
			t.Fatalf("execute %s: %v", taskID, err)
		}
		switch v := ev.(type) {
		case *a2a.Task:
			out = v
		case *a2a.TaskArtifactUpdateEvent:
			out.Artifacts = append(out.Artifacts, v.Artifact)
		case *a2a.TaskStatusUpdateEvent:
			out.Status = v.Status
		}
	}
	return out
}
