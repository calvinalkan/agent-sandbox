package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strconv"
)

const (
	systemdScopeActiveEnv = "AGENT_SANDBOX_LIMITS_ACTIVE"
	systemdScopeArgsEnv   = "AGENT_SANDBOX_LIMITS_ARGS_JSON"
)

// runViaSystemdScopeIfNeeded re-execs agent-sandbox inside a transient
// systemd user scope when cgroup-backed limits are configured.
//
// The first host-side agent-sandbox process loads config, sees limits, and runs:
//
//	systemd-run --user --scope [properties...] -- /path/to/agent-sandbox
//
// The original argv is JSON-encoded into systemdScopeArgsEnv because the
// systemd re-entry intentionally starts with only argv0. The re-entered process
// restores those args before normal flag parsing. The systemdScopeActiveEnv
// marker prevents recursive systemd-run wrapping.
//
// Return values are:
//   - exitCode: exit code from the systemd-run child when didRun is true
//   - didRun: true when this process delegated execution to systemd-run and the
//     caller should immediately return exitCode
//   - err: setup/start error for the systemd-run delegation
//
// This is a host-side safety mechanism, not a security boundary. Actual
// enforcement comes from the systemd cgroup properties, not from the env marker.
func runViaSystemdScopeIfNeeded(
	ctx context.Context,
	stdin io.Reader,
	stdout,
	stderr io.Writer,
	args []string,
	env map[string]string,
	limits systemdScopeLimitsConfig,
) (int, bool, error) {
	if !limits.IsAnyEnabled() {
		return 0, false, nil
	}

	if env[systemdScopeActiveEnv] == "1" {
		return 0, false, nil
	}

	insideSandbox, err := isInsideSandbox()
	if err != nil {
		return 0, false, fmt.Errorf("checking if inside sandbox: %w", err)
	}

	if insideSandbox {
		return 0, false, nil
	}

	_, err = exec.LookPath("systemd-run")
	if err != nil {
		return 0, false, errors.New("resource limits require systemd-run in PATH")
	}

	self, err := getSelfBinary()
	if err != nil {
		return 0, false, err
	}

	// Long-lived agents supervise short-lived tool processes. Let the cgroup OOM
	// killer terminate the selected memory offender while leaving the agent and
	// its transport alive to report that failure. `OOMPolicy=kill` would instead
	// turn one runaway tool into a full agent-session disconnect.
	systemdArgs := []string{
		"--user",
		"--scope",
		"--quiet",
		"--collect",
		"--property=OOMPolicy=continue",
	}

	if limits.Memory != "" {
		systemdArgs = append(systemdArgs, "--property=MemoryMax="+limits.Memory)
	}

	if limits.Swap != "" {
		systemdArgs = append(systemdArgs, "--property=MemorySwapMax="+limits.Swap)
	}

	if limits.Tasks != 0 {
		systemdArgs = append(systemdArgs, "--property=TasksMax="+strconv.FormatUint(limits.Tasks, 10))
	}

	if limits.CPU != "" {
		systemdArgs = append(systemdArgs, "--property=CPUQuota="+limits.CPU)
	}

	systemdArgs = append(systemdArgs, "--", self)

	encodedArgs, err := json.Marshal(args)
	if err != nil {
		return 0, false, fmt.Errorf("encoding systemd-run re-exec args: %w", err)
	}

	cmd := exec.CommandContext(ctx, "systemd-run", systemdArgs...)
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	env[systemdScopeActiveEnv] = "1"
	env[systemdScopeArgsEnv] = string(encodedArgs)
	cmd.Env = envMapToSlice(env)

	err = cmd.Run()
	if err == nil {
		return 0, true, nil
	}

	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), true, nil
	}

	return 0, true, fmt.Errorf("running systemd scope: %w", err)
}

// restoreArgsFromSystemdRunReexec restores the original CLI argv after the
// systemd-run re-entry.
//
// During delegation, runViaSystemdScopeIfNeeded executes only the agent-sandbox
// binary under systemd-run and stores the full original argv in
// systemdScopeArgsEnv. On re-entry, argv therefore looks like:
//
//	["agent-sandbox"]
//
// This function replaces that minimal argv with the stored original argv.
// Restoration is intentionally narrow: it only happens when the active marker is
// set, stored args exist, and the current argv shape is exactly the top-level
// agent-sandbox re-entry. That prevents leaked env from affecting multicall
// wrapper invocations such as argv0="git" inside the bwrap sandbox.
func restoreArgsFromSystemdRunReexec(args []string, env map[string]string) ([]string, error) {
	if env[systemdScopeActiveEnv] != "1" || env[systemdScopeArgsEnv] == "" {
		return args, nil
	}

	if len(args) != 1 || filepath.Base(args[0]) != agentSandboxExecutableName {
		return args, nil
	}

	var restored []string

	err := json.Unmarshal([]byte(env[systemdScopeArgsEnv]), &restored)
	if err != nil {
		return nil, fmt.Errorf("decoding systemd-run re-exec args: %w", err)
	}

	if len(restored) == 0 {
		return nil, errors.New("decoding systemd-run re-exec args: empty argv")
	}

	return restored, nil
}

// IsAnyEnabled reports whether at least one systemd scope property was
// configured. If false, agent-sandbox starts bwrap directly without systemd-run.
func (l systemdScopeLimitsConfig) IsAnyEnabled() bool {
	return l.Memory != "" || l.Swap != "" || l.Tasks != 0 || l.CPU != ""
}
