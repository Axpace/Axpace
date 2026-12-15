package executor

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/axpace/axpace/internal/config"
)

// ContainerWorkDir is the mount point and working directory inside isolated containers (and Linux bwrap).
const ContainerWorkDir = "/workspace"

// runtimeHostEnvKeys lists host environment variables forwarded to the docker/podman CLI process
// itself so it can reach the local container daemon without exposing unrelated host secrets.
var runtimeHostEnvKeys = []string{
	"PATH",
	"HOME",
	"USER",
	"LOGNAME",
	"TMPDIR",
	"DOCKER_HOST",
	"DOCKER_CONFIG",
	"DOCKER_CONTEXT",
	"DOCKER_TLS_VERIFY",
	"DOCKER_CERT_PATH",
	"XDG_RUNTIME_DIR",
	"XDG_CONFIG_HOME",
	"CONTAINER_HOST",
	"CONTAINER_CONNECTION",
	"PODMAN_CONNECTIONS_CONF",
	"PODMAN_IGNORE_CGROUPSV1_WARNING",
}

// ContainerName returns a safe Docker/Podman container name for a task.
func ContainerName(taskID a2a.TaskID) string {
	if taskID == "" {
		var b [8]byte
		_, _ = rand.Read(b[:])
		return "axpace-r" + hex.EncodeToString(b[:])
	}
	return "axpace-" + SafeName(string(taskID))
}

// ResolveContainerRuntime locates the preferred container runtime ("docker" or "podman"),
// or auto-detects docker then podman when preferred is empty.
func ResolveContainerRuntime(preferred string) (string, error) {
	if preferred != "" {
		p, err := exec.LookPath(preferred)
		if err != nil {
			return "", fmt.Errorf("컨테이너 런타임 %q를 찾을 수 없습니다: %v", preferred, err)
		}
		return p, nil
	}
	for _, name := range []string{"docker", "podman"} {
		if p, err := exec.LookPath(name); err == nil {
			return p, nil
		}
	}
	return "", errors.New("컨테이너 런타임(docker 또는 podman)을 PATH에서 찾을 수 없습니다")
}

// BuildContainerArgs constructs hardened `docker run` / `podman run` arguments for an external request.
// Whitelisted PassEnv variables are passed as `-e KEY` (without values) so secrets do not appear in
// host process argument lists; their values must be supplied via ContainerHostEnv.
func BuildContainerArgs(containerName, hostWorkDir string, iso config.Isolation, envLookup func(string) (string, bool), innerBin string, innerArgs []string) []string {
	iso = iso.WithDefaults()
	args := []string{
		"run", "--rm", "-i",
		"--name", containerName,
		"--network", iso.Network,
	}
	if iso.IsReadOnly() {
		args = append(args, "--read-only")
	}
	args = append(args,
		"--tmpfs", "/tmp:rw,noexec,nosuid,size=512m",
		"--cap-drop", "ALL",
		"--security-opt", "no-new-privileges:true",
		"--pids-limit", strconv.Itoa(iso.PIDsLimit),
		"--memory", iso.Memory,
		"--cpus", iso.CPUs,
		"--workdir", ContainerWorkDir,
		"-v", hostWorkDir+":"+ContainerWorkDir+":rw",
	)
	if envLookup != nil {
		seen := map[string]bool{}
		for _, k := range iso.PassEnv {
			if !isAllowedPassEnv(k) || seen[k] {
				continue
			}
			if _, ok := envLookup(k); ok {
				seen[k] = true
				args = append(args, "-e", k)
			}
		}
	}
	args = append(args, iso.Image, innerBin)
	args = append(args, innerArgs...)
	return args
}

// ContainerHostEnv builds a minimal environment for the docker/podman client process containing only
// daemon connection variables and explicitly whitelisted PassEnv variables.
func ContainerHostEnv(iso config.Isolation, envLookup func(string) (string, bool)) []string {
	if envLookup == nil {
		envLookup = os.LookupEnv
	}
	seen := map[string]bool{}
	var out []string
	add := func(k string) {
		if seen[k] || strings.HasPrefix(k, "AXPACE_") {
			return
		}
		if v, ok := envLookup(k); ok {
			seen[k] = true
			out = append(out, k+"="+v)
		}
	}
	for _, k := range runtimeHostEnvKeys {
		add(k)
	}
	for _, k := range iso.PassEnv {
		if isAllowedPassEnv(k) {
			add(k)
		}
	}
	return out
}

func isAllowedPassEnv(k string) bool {
	if k == "" || strings.HasPrefix(k, "AXPACE_") {
		return false
	}
	for i, r := range k {
		isLetter := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_'
		isDigit := r >= '0' && r <= '9'
		if !isLetter && !(i > 0 && isDigit) {
			return false
		}
	}
	return true
}

// BuildSeatbeltProfile generates a macOS sandbox-exec (SBPL) profile that confines writes to
// workDir and tmpDir and denies reading user files outside those folders and system paths.
func BuildSeatbeltProfile(workDir, tmpDir string, allowNetwork bool, extraReadPaths ...string) string {
	work := resolveSandboxPath(workDir)
	tmp := resolveSandboxPath(tmpDir)

	var b strings.Builder
	b.WriteString("(version 1)\n")
	b.WriteString("(deny default)\n")
	b.WriteString("(import \"system.sb\")\n")
	b.WriteString("(allow process-exec)\n")
	b.WriteString("(allow process-fork)\n")
	b.WriteString("(allow signal (target self))\n")
	b.WriteString("(allow file-read-metadata (subpath \"/\"))\n")
	b.WriteString("(allow file-read*\n")
	systemRead := []string{
		"/usr",
		"/bin",
		"/sbin",
		"/System",
		"/Library",
		"/opt/homebrew",
		"/dev",
		"/private/var/db",
		"/private/etc",
		"/private/var/select",
	}
	seen := map[string]bool{}
	for _, p := range systemRead {
		seen[p] = true
		fmt.Fprintf(&b, "  (subpath %s)\n", sbplQuote(p))
	}
	for _, raw := range extraReadPaths {
		p := resolveSandboxPath(raw)
		if p == "" || p == "/" || seen[p] {
			continue
		}
		seen[p] = true
		fmt.Fprintf(&b, "  (subpath %s)\n", sbplQuote(p))
	}
	b.WriteString(")\n")
	b.WriteString("(allow file-read* file-write*\n")
	for _, dev := range []string{"/dev/null", "/dev/zero", "/dev/random", "/dev/urandom", "/dev/tty", "/dev/dtracehelper"} {
		fmt.Fprintf(&b, "  (literal %s)\n", sbplQuote(dev))
	}
	if work != "" {
		fmt.Fprintf(&b, "  (subpath %s)\n", sbplQuote(work))
	}
	if tmp != "" && tmp != work {
		fmt.Fprintf(&b, "  (subpath %s)\n", sbplQuote(tmp))
	}
	b.WriteString(")\n")
	if allowNetwork {
		b.WriteString("(allow network-outbound)\n")
		b.WriteString("(allow network-inbound)\n")
		b.WriteString("(allow system-socket)\n")
	}
	return b.String()
}

// BuildBwrapArgs constructs Linux bubblewrap (bwrap) arguments binding workDir to /workspace
// and tmpDir to /tmp with isolated PID, IPC, UTS (and optionally network) namespaces.
func BuildBwrapArgs(workDir, tmpDir string, allowNetwork bool, innerBin string, innerArgs []string, extraROPaths ...string) []string {
	args := []string{
		"--unshare-pid",
		"--unshare-ipc",
		"--unshare-uts",
	}
	if !allowNetwork {
		args = append(args, "--unshare-net")
	}
	args = append(args,
		"--die-with-parent",
		"--ro-bind", "/usr", "/usr",
		"--ro-bind-try", "/lib", "/lib",
		"--ro-bind-try", "/lib64", "/lib64",
		"--ro-bind-try", "/bin", "/bin",
		"--ro-bind-try", "/sbin", "/sbin",
		"--ro-bind-try", "/etc", "/etc",
		"--dev", "/dev",
		"--proc", "/proc",
	)
	seen := map[string]bool{}
	for _, p := range extraROPaths {
		p = filepath.Clean(p)
		if p == "" || p == "." || p == "/" || seen[p] || isStandardSystemPath(p) {
			continue
		}
		seen[p] = true
		args = append(args, "--ro-bind-try", p, p)
	}
	args = append(args,
		"--bind", workDir, ContainerWorkDir,
		"--bind", tmpDir, "/tmp",
		"--chdir", ContainerWorkDir,
		"--", innerBin,
	)
	args = append(args, innerArgs...)
	return args
}

func isStandardSystemPath(p string) bool {
	for _, prefix := range []string{"/usr", "/lib", "/lib64", "/bin", "/sbin", "/etc", "/dev", "/proc"} {
		if p == prefix || strings.HasPrefix(p, prefix+"/") {
			return true
		}
	}
	return false
}

func resolveSandboxPath(p string) string {
	if p == "" {
		return ""
	}
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

func sbplQuote(s string) string {
	return strconv.Quote(s)
}

func sandboxBinReadDirs(bin string) []string {
	resolved, err := exec.LookPath(bin)
	if err != nil {
		return nil
	}
	home, _ := os.UserHomeDir()
	homeReal := resolveSandboxPath(home)
	seen := map[string]bool{}
	var dirs []string
	addDir := func(p string) {
		d := resolveSandboxPath(filepath.Dir(p))
		if d == "" || d == "/" || d == homeReal || seen[d] {
			return
		}
		seen[d] = true
		dirs = append(dirs, d)
	}
	addDir(resolved)
	if target, err := filepath.EvalSymlinks(resolved); err == nil && target != resolved {
		addDir(target)
	}
	return dirs
}

func withEnvOverride(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			continue
		}
		out = append(out, kv)
	}
	return append(out, prefix+value)
}
