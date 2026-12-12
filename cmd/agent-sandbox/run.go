package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	flag "github.com/spf13/pflag"
)

const (
	// agentSandboxExecutableName is the canonical name of the agent-sandbox binary.
	//
	// Inside the sandbox we rely on argv0-based dispatch: wrapped commands execute
	// the agent-sandbox ELF launcher but argv0 is the wrapped command name (e.g.
	// "git"), while normal CLI usage uses argv0 == "agent-sandbox".
	agentSandboxExecutableName = "agent-sandbox"

	// exitCodeSIGINT is the exit code when the process is interrupted by SIGINT (128 + 2).
	exitCodeSIGINT = 130

	// cleanupTimeout is how long to wait for graceful shutdown before force-killing.
	cleanupTimeout = 10 * time.Second
)

// Run is the main entry point that isolates the entire logic from global state like stdin/stdout/stderr and env.
// Returns exit code.
// sigCh can be nil if signal handling is not needed (e.g., in tests).
func Run(stdin io.Reader, stdout, stderr io.Writer, args []string, env map[string]string, sigCh <-chan os.Signal) int {
	err := checkPlatformPrerequisites()
	if err != nil {
		fprintError(stderr, err)

		return 1
	}

	args, err = restoreArgsFromSystemdRunReexec(args, env)
	if err != nil {
		fprintError(stderr, err)

		return 1
	}

	// As a first step, check if we're in "multicall mode".
	//
	// When a command like "git" is wrapped, the agent-sandbox binary is mounted
	// over the real git binary. When git is invoked, argv[0] is "git" but the
	// actual binary is agent-sandbox. The multicall dispatcher detects this
	// (argv[0] != "agent-sandbox") and routes to the appropriate handler.
	//
	// See: multicall.go
	if len(args) > 0 {
		invoked := filepath.Base(args[0])

		insideSandbox, insideErr := isInsideSandbox()
		if insideErr != nil {
			fprintError(stderr, fmt.Errorf("checking if inside sandbox: %w", insideErr))

			return 1
		}

		if invoked != agentSandboxExecutableName && insideSandbox && isWrappedCommandName(invoked) {
			err = runMulticall(context.Background(), invoked, args[1:], stdin, stdout, stderr, env)
			if err != nil {
				var exitErr *exec.ExitError
				if errors.As(err, &exitErr) {
					// Pass through errors from scripts without printing to stderr (its already connected)
					return exitErr.ExitCode()
				}

				fprintError(stderr, err)

				return 1
			}

			return 0
		}
	}

	flags := flag.NewFlagSet(agentSandboxExecutableName, flag.ContinueOnError)
	// Stop parsing at first non-flag (the command),
	// important, oterhwise we can't find where the "real" command begins.
	flags.SetInterspersed(false)
	flags.Usage = func() {}
	flags.SetOutput(&strings.Builder{})

	flagHelp := flags.BoolP("help", "h", false, "Show help")
	flagVersion := flags.BoolP("version", "v", false, "Show version and exit")
	flagCheck := flags.Bool("check", false, "Check if running inside sandbox and exit")

	flagCwd := flags.StringP("cwd", "C", "", "Run as if started in `dir`")
	flagConfig := flags.StringP("config", "c", "", "Use specified config `file`")

	flags.Bool("network", true, "Enable network access")
	flags.Bool("docker", false, "Enable docker socket access")
	flags.Bool("dry-run", false, "Print bwrap command without executing")
	flags.Bool("debug", false, "Print sandbox startup details to stderr")
	flags.String("memory", "", "Set recursive cgroup RAM limit, e.g. 12G, 512M; use systemd size suffixes, not GB/MB")
	flags.String("swap", "", "Set recursive cgroup swap limit, e.g. 1G, 512M, or 0; use systemd size suffixes")
	flags.Uint64("tasks", 0, "Set recursive cgroup task/thread limit")
	flags.String("cpu", "", "Set optional recursive CPU quota, e.g. 300%")
	flags.StringArray("ro", nil, "Add read-only path")
	flags.StringArray("rw", nil, "Add read-write path")
	flags.StringArray("exclude", nil, "Add excluded path")
	flags.StringArray("device", nil, "Expose a device node under /dev")
	flags.StringArray("cmd", nil, "Command wrapper override (KEY=VALUE, repeatable)")

	err = flags.Parse(args[1:])
	if err != nil {
		fprintError(stderr, err)
		fprintln(stderr)
		printUsage(stderr)

		return 1
	}

	if *flagVersion {
		fprintf(stdout, "%s\n", formatVersion())

		return 0
	}

	if *flagCheck {
		inside, insideErr := isInsideSandbox()
		if insideErr != nil {
			fprintError(stderr, fmt.Errorf("checking if inside sandbox: %w", insideErr))

			return 1
		}

		if inside {
			fprintln(stdout, "inside sandbox")

			return 0
		}

		fprintln(stdout, "outside sandbox")

		return 1
	}

	commandAndArgs := flags.Args()

	if *flagHelp || len(commandAndArgs) == 0 {
		printUsage(stdout)

		return 0
	}

	cfg, err := LoadConfig(LoadConfigInput{
		WorkDirOverride: *flagCwd,
		ConfigPath:      *flagConfig,
		EnvVars:         env,
		CLIFlags:        flags,
	})
	if err != nil {
		fprintError(stderr, err)

		return 1
	}

	debugEnabled, _ := flags.GetBool("debug")

	var debug *DebugLogger
	if debugEnabled {
		debug = NewDebugLogger(stderr)
		debug.Version()
	}

	debug.Config(&cfg, flags)

	// Create nested contexts for two-stage shutdown:
	// - termCtx cancellation triggers SIGTERM (graceful shutdown)
	// - killCtx cancellation triggers SIGKILL (force kill)
	killCtx, kill := context.WithCancel(context.Background())
	defer kill()

	termCtx, terminate := context.WithCancel(killCtx)
	defer terminate()

	ctx := WithKillContext(termCtx, killCtx)

	type sandboxResult struct {
		exitCode int
		err      error
	}

	done := make(chan sandboxResult, 1)

	dryRun, _ := flags.GetBool("dry-run")

	go func() {
		if !dryRun {
			systemdScopeExitCode, ranViaSystemdScope, systemdScopeErr := runViaSystemdScopeIfNeeded(
				ctx,
				stdin,
				stdout,
				stderr,
				args,
				env,
				cfg.Limits,
			)
			if systemdScopeErr != nil {
				done <- sandboxResult{err: systemdScopeErr}

				return
			}

			if ranViaSystemdScope {
				done <- sandboxResult{exitCode: systemdScopeExitCode}

				return
			}
		}

		// These env vars are only for the host-side systemd re-entry. Do not expose
		// them to the sandboxed command environment, where wrapped commands also run
		// the agent-sandbox binary in multicall mode.
		delete(env, systemdScopeActiveEnv)
		delete(env, systemdScopeArgsEnv)

		exitCode, execErr := ExecuteSandbox(ctx, &ExecuteSandboxInput{
			Stdin:  stdin,
			Stdout: stdout,
			Stderr: stderr,
			Config: &cfg,
			Env:    env,
			Args:   commandAndArgs,
			Debug:  debug,
			DryRun: dryRun,
		})
		done <- sandboxResult{exitCode: exitCode, err: execErr}
	}()

	if sigCh == nil {
		result := <-done
		if result.err != nil {
			fprintError(stderr, result.err)

			return 1
		}

		return result.exitCode
	}

	select {
	case result := <-done:
		if result.err != nil {
			fprintError(stderr, result.err)

			return 1
		}

		return result.exitCode
	case <-sigCh:
		fprintln(stderr, "Interrupted, waiting up to 10s for cleanup... (Ctrl+C again to force exit)")
		terminate()
	}

	select {
	case result := <-done:
		if result.err != nil {
			fprintError(stderr, result.err)

			return 1
		}

		fprintln(stderr, "Cleanup complete.")

		return exitCodeSIGINT
	case <-time.After(cleanupTimeout):
		fprintln(stderr, "Cleanup timed out, forced exit.")
		kill()
		<-done

		return exitCodeSIGINT
	case <-sigCh:
		fprintln(stderr, "Forced exit.")
		kill()
		<-done

		return exitCodeSIGINT
	}
}

const usageHelp = `agent-sandbox - filesystem sandbox for agentic coding workflows

Usage: agent-sandbox [flags] <command> [args]
  Flags must precede <command>; everything after <command> passes through unchanged.

Flags:
  -h, --help             Show help
  -v, --version          Show version and exit
      --check            Check if inside sandbox (exit 0 inside, 1 outside)
  -C, --cwd <dir>        Run as if started in <dir>
  -c, --config <file>    Use specified config file instead of project config
      --network          Enable network access (default: true; use --network=false to disable)
      --docker           Enable docker socket access (default: false)
      --dry-run          Print bwrap command without executing
      --debug            Print config, mount resolution, and startup details to stderr
      --memory <size>    Set recursive cgroup RAM limit, e.g. 12G, 512M (systemd suffixes: K/M/G/T, not KB/MB/GB/TB)
      --swap <size>      Set recursive cgroup swap limit, e.g. 1G, 512M, or 0
      --tasks <n>        Set recursive cgroup task/thread limit
      --cpu <quota>      Set optional recursive CPU quota, e.g. 300%
      --ro <path>        Add read-only path or glob (repeatable)
      --rw <path>        Add read-write path or glob (repeatable)
      --exclude <path>   Mask/hide path or glob (repeatable)
      --device <path>    Expose a device node under /dev, e.g. /dev/kvm (repeatable)
      --cmd <key=value>  Command rule override: true (raw), false (block), @git, or <script> (repeatable)

Defaults & Isolation:
  • Root filesystem (/) is read-only; cwd (-C) and /tmp are read-write.
  • ~/.ssh, ~/.gnupg, and ~/.aws are masked; sandbox config, git hooks/config,
    and detected lint configs are read-only; git uses the @git safety wrapper.
  • A missing <cwd>/.agent-sandbox.jsonc is created as a placeholder ({})
    so that sandboxed processes cannot plant a project config there; in a
    git work tree, the placeholder is added to the repo's info/exclude.
  • Specificity: exact path beats glob, deeper path beats ancestor, later layer
    wins (CLI > project > global > preset); within a layer: exclude > ro > rw.

Config (JSONC) & Precedence:
  • Order: defaults -> presets -> global (~/.config/agent-sandbox/config.jsonc
    or $XDG_CONFIG_HOME/...) -> project (<cwd>/.agent-sandbox.jsonc, or -c) -> CLI.
  • Legacy .json config names are rejected; rename them to .jsonc.
  • Keys: filesystem.{presets,ro,rw,exclude,devices}, commands, limits.{memory,swap,tasks,cpu},
    network, docker. (Comments and trailing commas allowed; ~ expands, $ENV does not.)

Presets (default: @all; disable with !@all or !@name):
  • @base       cwd RW, ~ RO, secrets excluded (~/.ssh, ~/.gnupg, ~/.aws)
  • @caches     build caches RW (~/.cache, ~/go, ~/.bun, ~/.npm, ~/.cargo)
  • @agents     agent state RW (~/.codex, ~/.claude, ~/.claude.json, ~/.pi, ~/.gemini, ~/.config/antigravity)
  • @git        protect .git/hooks & config (supports subdirs and linked/bare worktrees)
  • @git-strict also lock tags & non-current branch refs RO
  • @lint/all   protect lint configs (@lint/ts, @lint/go, @lint/python)

Examples:
  agent-sandbox echo hello
  agent-sandbox --network=false bash
  agent-sandbox --memory 12G --swap 1G --tasks 256 pi
  agent-sandbox --memory 8G --swap 0 --cpu 300% claude
  agent-sandbox --ro /data --rw /tmp/out my-script.sh
  agent-sandbox --device /dev/kvm make vm
  agent-sandbox --cmd git=true --dry-run git status
  agent-sandbox --check`

func printUsage(output io.Writer) {
	fprintln(output, usageHelp)
}

func fprintln(out io.Writer, a ...any) {
	_, _ = fmt.Fprintln(out, a...)
}

func fprintf(out io.Writer, format string, a ...any) {
	_, _ = fmt.Fprintf(out, format, a...)
}

func fprintError(out io.Writer, err error) {
	if isTerminal() {
		fprintln(out, "\033[31magent-sandbox: error:\033[0m", err)
	} else {
		fprintln(out, "agent-sandbox: error:", err)
	}
}

func formatVersion() string {
	if version == "source" {
		return fmt.Sprintf("agent-sandbox (built from source, %s)", date)
	}

	return fmt.Sprintf("agent-sandbox %s (%s, %s)", version, commit, date)
}

func isTerminal() bool {
	stat, err := os.Stdin.Stat()
	if err != nil {
		return false
	}

	return (stat.Mode() & os.ModeCharDevice) != 0
}

func checkPlatformPrerequisites() error {
	if runtime.GOOS != "linux" {
		return errors.New("checking platform prerequisites: requires Linux (bwrap uses Linux namespaces)")
	}

	if os.Getuid() == 0 {
		return errors.New("checking platform prerequisites: cannot run as root (use a regular user account)")
	}

	_, err := exec.LookPath("bwrap")
	if err != nil {
		return errors.New("checking platform prerequisites: bwrap not found in PATH (install bubblewrap and ensure bwrap is on PATH)")
	}

	return nil
}
