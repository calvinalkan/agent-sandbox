package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func Test_Run_Shows_Help_When_No_Args(t *testing.T) {
	t.Parallel()

	c := NewCLITester(t)
	stdout, _, code := c.Run()

	if code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}

	AssertContains(t, stdout, "agent-sandbox - filesystem sandbox")
	AssertContains(t, stdout, "Flags:")
}

func Test_Run_Shows_Help_When_Help_Flag(t *testing.T) {
	t.Parallel()

	c := NewCLITester(t)
	stdout, _, code := c.Run("--help")

	if code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}

	AssertContains(t, stdout, "agent-sandbox - filesystem sandbox")
	AssertContains(t, stdout, "Flags:")
}

func Test_Run_Shows_Help_When_H_Flag(t *testing.T) {
	t.Parallel()

	c := NewCLITester(t)
	stdout, _, code := c.Run("-h")

	if code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}

	AssertContains(t, stdout, "agent-sandbox - filesystem sandbox")
	AssertContains(t, stdout, "Flags:")
}

func Test_Run_Global_Help_Shows_Description_And_Examples(t *testing.T) {
	t.Parallel()

	c := NewCLITester(t)
	stdout, _, code := c.Run("--help")

	if code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}

	// Verify tagline is present
	AssertContains(t, stdout, "agent-sandbox - filesystem sandbox for agentic coding workflows")

	// Verify examples are present
	AssertContains(t, stdout, "Examples:")
	AssertContains(t, stdout, "agent-sandbox echo hello")
	AssertContains(t, stdout, "agent-sandbox --memory 12G --swap 1G --tasks 256 pi")
}

func Test_Run_Shows_Version_When_Version_Flag(t *testing.T) {
	t.Parallel()

	c := NewCLITester(t)
	stdout, _, code := c.Run("--version")

	if code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}

	AssertContains(t, stdout, "agent-sandbox")
	// When built from source (no ldflags), show cleaner output
	AssertContains(t, stdout, "built from source")
}

func Test_Run_Shows_Version_When_V_Flag(t *testing.T) {
	t.Parallel()

	c := NewCLITester(t)
	stdout, _, code := c.Run("-v")

	if code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}

	AssertContains(t, stdout, "agent-sandbox")
	AssertContains(t, stdout, "built from source")
}

func Test_Run_Version_Flag_In_Help_Output(t *testing.T) {
	t.Parallel()

	c := NewCLITester(t)
	stdout, _, code := c.Run("--help")

	if code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}

	AssertContains(t, stdout, "--version")
	AssertContains(t, stdout, "Show version")
}

func Test_Run_Help_Shows_Config_Short_Flag(t *testing.T) {
	t.Parallel()

	c := NewCLITester(t)
	stdout, _, code := c.Run("--help")

	if code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}

	// Verify -c, --config is shown in help
	AssertContains(t, stdout, "-c, --config")
}

func Test_Run_Error_Output_Contains_Error_Prefix(t *testing.T) {
	t.Parallel()

	c := NewCLITester(t)
	_, stderr, code := c.Run("--unknown-flag")

	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}

	// Error output should contain "error:" (may or may not have ANSI codes depending on TTY)
	if !strings.Contains(stderr, "error:") {
		t.Errorf("stderr should contain 'error:', got: %s", stderr)
	}
}

func Test_Run_Fails_With_Error_When_Unknown_Flag(t *testing.T) {
	t.Parallel()

	c := NewCLITester(t)

	_, stderr, code := c.Run("--unknown", "echo", "hello")

	if code != 1 {
		t.Errorf("expected exit code 1, got %d", code)
	}

	AssertContains(t, stderr, "unknown flag: --unknown")
	AssertContains(t, stderr, "Usage:")
}

func Test_Run_Shows_Blank_Line_Between_Flag_Error_And_Usage(t *testing.T) {
	t.Parallel()

	c := NewCLITester(t)

	_, stderr, code := c.Run("--unknown", "echo", "hello")

	if code != 1 {
		t.Errorf("expected exit code 1, got %d", code)
	}

	// Error message should be followed by blank line before usage help
	// Note: may have ANSI color codes, so check for the pattern without color codes
	if !strings.Contains(stderr, "unknown flag: --unknown") || !strings.Contains(stderr, "\n\nagent-sandbox") {
		t.Errorf("expected error followed by blank line and usage, got: %s", stderr)
	}
}

func Test_Run_Help_Shows_Check_Flag(t *testing.T) {
	t.Parallel()

	c := NewCLITester(t)
	stdout, _, code := c.Run("--help")

	if code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}

	AssertContains(t, stdout, "--check")
}

func Test_Run_Help_Shows_Network_Flag(t *testing.T) {
	t.Parallel()

	c := NewCLITester(t)
	stdout, _, code := c.Run("--help")

	if code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}

	AssertContains(t, stdout, "--network")
}

func Test_Run_Help_Shows_Resource_Limit_Flags_When_Help_Flag_Is_Used(t *testing.T) {
	t.Parallel()

	c := NewCLITester(t)
	stdout, _, code := c.Run("--help")

	if code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}

	AssertContains(t, stdout, "--memory <size>")
	AssertContains(t, stdout, "--swap <size>")
	AssertContains(t, stdout, "--tasks <n>")
	AssertContains(t, stdout, "--cpu <quota>")
}

func Test_Run_Reexecs_Through_Systemd_Scope_And_Runs_Git_Wrapper_When_Limits_Are_Configured(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)

	workDir := t.TempDir()
	homeDir := t.TempDir()
	tmpDir := t.TempDir()
	xdgDir := t.TempDir()
	fakeBinDir := t.TempDir()

	// The command we run later calls `git status`. Initializing a real repo makes
	// that command exercise the normal git wrapper/multicall path inside bwrap.
	NewGitRepoAt(t, workDir)

	// Project config enables all systemd scope properties. The test asserts these
	// exact values are translated into systemd-run -p/--property arguments.
	mustWriteFile(t, filepath.Join(workDir, ".agent-sandbox.jsonc"), `{
		"limits": {
			"memory": "64M",
			"swap": "0",
			"tasks": 123,
			"cpu": "150%"
		}
	}`)

	// The fake systemd-run lets this test cover our systemd integration without
	// requiring a real user systemd bus in the test environment.
	//
	// It behaves like the small subset of systemd-run we rely on:
	//   - record every argv entry it received, so assertions can verify the
	//     generated --property=... cgroup settings
	//   - record the re-entry env vars, so assertions can verify agent-sandbox set
	//     the loop-prevention marker and original-argv payload
	//   - scan to the `--` separator and exec the command after it, matching
	//     `systemd-run ... -- /path/to/agent-sandbox`
	//
	// That final exec is important: the test does not stop at "called systemd-run".
	// It continues into the real agent-sandbox re-entry and then into real bwrap.
	fakeSystemdRunArgvOutputPath := filepath.Join(t.TempDir(), "fake-systemd-run-argv.txt")
	fakeSystemdRunScopeActiveEnvOutputPath := filepath.Join(t.TempDir(), "fake-systemd-run-scope-active-env.txt")
	fakeSystemdRunScopeArgsJSONEnvOutputPath := filepath.Join(t.TempDir(), "fake-systemd-run-scope-args-json-env.txt")

	fakeSystemdRun := filepath.Join(fakeBinDir, "systemd-run")

	err := os.WriteFile(fakeSystemdRun, []byte(`#!/usr/bin/env bash
set -euo pipefail
# Test-only output path: where this fake writes the complete systemd-run argv.
printf '%s\n' "$@" > "$FAKE_SYSTEMD_RUN_ARGV_OUTPUT_PATH"
# Test-only output path: where this fake writes AGENT_SANDBOX_LIMITS_ACTIVE.
printf '%s\n' "${AGENT_SANDBOX_LIMITS_ACTIVE:-}" > "$FAKE_SYSTEMD_RUN_SCOPE_ACTIVE_ENV_OUTPUT_PATH"
# Test-only output path: where this fake writes AGENT_SANDBOX_LIMITS_ARGS_JSON.
printf '%s\n' "${AGENT_SANDBOX_LIMITS_ARGS_JSON:-}" > "$FAKE_SYSTEMD_RUN_SCOPE_ARGS_JSON_ENV_OUTPUT_PATH"
# Find systemd-run's command separator: everything after -- is the command to exec.
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--" ]; then
    # Drop the -- separator, then replace this fake process with the requested command.
    shift
    exec "$@"
  fi
  # Skip systemd-run flags/properties until the separator is found.
  shift
done
echo "fake systemd-run: missing --" >&2
exit 97
`), 0o755)
	if err != nil {
		t.Fatalf("failed to write fake systemd-run: %v", err)
	}

	// Put fakeBinDir first so agent-sandbox finds our fake systemd-run, while all
	// other commands still resolve from the normal system PATH. The FAKE_SYSTEMD_RUN_*
	// variables are test-only output paths consumed by the fake systemd-run script.
	env := map[string]string{
		"HOME":                              homeDir,
		"PATH":                              fakeBinDir + ":" + systemPath(),
		"TMPDIR":                            tmpDir,
		"XDG_CONFIG_HOME":                   xdgDir,
		"FAKE_SYSTEMD_RUN_ARGV_OUTPUT_PATH": fakeSystemdRunArgvOutputPath,
		"FAKE_SYSTEMD_RUN_SCOPE_ACTIVE_ENV_OUTPUT_PATH":    fakeSystemdRunScopeActiveEnvOutputPath,
		"FAKE_SYSTEMD_RUN_SCOPE_ARGS_JSON_ENV_OUTPUT_PATH": fakeSystemdRunScopeArgsJSONEnvOutputPath,
	}

	// This starts the real binary. Expected flow:
	//   1. outer agent-sandbox reads limits and calls fake systemd-run
	//   2. fake systemd-run records env/args and execs agent-sandbox after `--`
	//   3. re-entered agent-sandbox restores the original argv
	//   4. re-entered agent-sandbox starts real bwrap
	//   5. bash runs inside bwrap
	//
	// The bash script verifies internal systemd re-entry env does not leak into
	// the sandbox, then runs git so the mounted git wrapper/multicall path is
	// exercised after re-entry.
	stdout, stderr, code := RunBinaryWithEnv(t, env, "-C", workDir, "bash", "-c", `
		printf 'sandbox-command-started\n'
		test -z "${AGENT_SANDBOX_LIMITS_ACTIVE-}"
		test -z "${AGENT_SANDBOX_LIMITS_ARGS_JSON-}"
		git status --short >/dev/null
		printf 'git-wrapper-ok\n'
	`)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstderr: %s", code, stderr)
	}

	AssertContains(t, stdout, "sandbox-command-started")
	AssertContains(t, stdout, "git-wrapper-ok")

	// Verify the config values became the intended systemd-run scope properties.
	systemdArgs := mustReadFile(t, fakeSystemdRunArgvOutputPath)
	AssertContains(t, systemdArgs, "--user")
	AssertContains(t, systemdArgs, "--scope")
	AssertContains(t, systemdArgs, "--property=MemoryMax=64M")
	AssertContains(t, systemdArgs, "--property=MemorySwapMax=0")
	AssertContains(t, systemdArgs, "--property=TasksMax=123")
	AssertContains(t, systemdArgs, "--property=CPUQuota=150%")
	AssertContains(t, systemdArgs, "--property=OOMPolicy=continue")

	// Verify the re-entry marker and original argv payload were passed only to the
	// systemd-run child. The bash script above separately checks they were scrubbed
	// before the sandboxed command environment was constructed.
	systemdScopeActive := strings.TrimSpace(mustReadFile(t, fakeSystemdRunScopeActiveEnvOutputPath))
	if systemdScopeActive != "1" {
		t.Fatalf("%s = %q, want 1", systemdScopeActiveEnv, systemdScopeActive)
	}

	systemdScopeArgs := mustReadFile(t, fakeSystemdRunScopeArgsJSONEnvOutputPath)
	AssertContains(t, systemdScopeArgs, "bash")
	AssertContains(t, systemdScopeArgs, "git-wrapper-ok")
}

func Test_Config_Uses_Defaults_When_No_Config_File(t *testing.T) {
	t.Parallel()

	c := NewCLITester(t)

	// Should work without any config file
	stdout, stderr, code := c.Run("--help")

	if code != 0 {
		t.Errorf("exit code = %d, want 0\nstderr: %s", code, stderr)
	}

	AssertContains(t, stdout, "agent-sandbox")
}

func Test_Config_Uses_Custom_Config_When_Config_Flag(t *testing.T) {
	t.Parallel()

	c := NewCLITester(t)
	c.WriteFile("custom-config.jsonc", `{"network": false}`)

	// Should load custom config without error
	stdout, stderr, code := c.Run("--config", "custom-config.jsonc", "--help")

	if code != 0 {
		t.Errorf("exit code = %d, want 0\nstderr: %s", code, stderr)
	}

	AssertContains(t, stdout, "agent-sandbox")
}

func Test_Config_Uses_Custom_Config_When_C_Short_Flag(t *testing.T) {
	t.Parallel()

	c := NewCLITester(t)
	c.WriteFile("custom-config.jsonc", `{"network": false}`)

	// Should load custom config without error using short flag -c
	stdout, stderr, code := c.Run("-c", "custom-config.jsonc", "--help")

	if code != 0 {
		t.Errorf("exit code = %d, want 0\nstderr: %s", code, stderr)
	}

	AssertContains(t, stdout, "agent-sandbox")
}

func Test_Config_Invalid_JSON_Returns_Error(t *testing.T) {
	t.Parallel()

	c := NewCLITester(t)
	c.WriteFile(".agent-sandbox.jsonc", `{invalid json}`)

	// Run a command (not --help) because help doesn't load config
	_, stderr, code := c.Run("echo", "hello")

	if code != 1 {
		t.Errorf("expected exit code 1 for invalid config, got %d", code)
	}

	AssertContains(t, stderr, "parsing config")
}

func Test_Config_Missing_Explicit_Config_Returns_Error(t *testing.T) {
	t.Parallel()

	c := NewCLITester(t)

	// Reference a config file that doesn't exist - should error
	_, stderr, code := c.Run("--config", "nonexistent.jsonc", "echo", "hello")

	if code != 1 {
		t.Fatalf("expected exit code 1, got %d", code)
	}

	AssertContains(t, stderr, "nonexistent.jsonc")
}

func Test_Config_Missing_Explicit_Config_Returns_Error_With_Short_Flag(t *testing.T) {
	t.Parallel()

	c := NewCLITester(t)

	// Reference a config file that doesn't exist using short flag -c
	_, stderr, code := c.Run("-c", "nonexistent.jsonc", "echo", "hello")

	if code != 1 {
		t.Fatalf("expected exit code 1, got %d", code)
	}

	AssertContains(t, stderr, "nonexistent.jsonc")
}

func Test_Config_XDG_CONFIG_HOME_Respected(t *testing.T) {
	t.Parallel()

	c := NewCLITester(t)

	// Create XDG config directory
	xdgConfig := c.Dir + "/xdg-config"
	c.WriteFile("xdg-config/agent-sandbox/config.jsonc", `{"network": false}`)

	// Set XDG_CONFIG_HOME in env
	c.Env["XDG_CONFIG_HOME"] = xdgConfig

	// Should load XDG config without error
	stdout, stderr, code := c.Run("--help")

	if code != 0 {
		t.Fatalf("expected exit code 0, got %d\nstderr: %s", code, stderr)
	}

	AssertContains(t, stdout, "agent-sandbox")
}

func Test_Config_XDG_CONFIG_HOME_Invalid_JSON_Returns_Error(t *testing.T) {
	t.Parallel()

	c := NewCLITester(t)

	// Create XDG config directory with invalid JSON
	xdgConfig := c.Dir + "/xdg-config"
	c.WriteFile("xdg-config/agent-sandbox/config.jsonc", `{invalid}`)

	c.Env["XDG_CONFIG_HOME"] = xdgConfig

	// Run a command (not --help) because help doesn't load config
	_, stderr, code := c.Run("echo", "hello")

	if code != 1 {
		t.Fatalf("expected exit code 1, got %d", code)
	}

	AssertContains(t, stderr, "parsing config")
}

func Test_Check_Flag_Inside_Sandbox(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)

	// Run --check inside a sandbox
	stdout, stderr, code := RunBinary(t, "echo", "hello")
	if code != 0 {
		t.Fatalf("failed to run sandbox: %s", stderr)
	}

	_ = stdout

	// The --check flag should return 0 inside sandbox
	stdout, _, code = RunBinary(t, "--check")
	// This runs OUTSIDE sandbox, so should return 1
	if code != 1 {
		t.Errorf("expected exit code 1 outside sandbox, got %d", code)
	}

	AssertContains(t, stdout, "outside sandbox")
}

func Test_Check_Flag_Outside_Sandbox(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t) // Skip if already inside sandbox

	c := NewCLITester(t)
	stdout, _, code := c.Run("--check")

	// Outside sandbox, should exit 1
	if code != 1 {
		t.Errorf("expected exit code 1 outside sandbox, got %d", code)
	}

	AssertContains(t, stdout, "outside sandbox")
}

func Test_Run_Help_Is_Self_Discoverable_When_Inspecting_CLI(t *testing.T) {
	t.Parallel()

	c := NewCLITester(t)
	stdout, _, code := c.Run("--help")

	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}

	for _, required := range []string{
		"Defaults & Isolation:",
		"Config (JSONC) & Precedence:",
		"Presets (default: @all; disable with !@all or !@name):",
		"~/.config/agent-sandbox/config.jsonc",
		"<cwd>/.agent-sandbox.jsonc",
		"Legacy .json config names are rejected",
		"A missing <cwd>/.agent-sandbox.jsonc is created as a placeholder ({})",
		"filesystem.{presets,ro,rw,exclude,devices}",
		"@git-strict",
		"~/.gemini",
		"~/.config/antigravity",
		"true (raw), false (block), @git",
		"exit 0 inside, 1 outside",
	} {
		AssertContains(t, stdout, required)
	}
}
