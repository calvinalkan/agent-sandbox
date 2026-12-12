package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func Test_Exec_Creates_Project_Config_Placeholder_When_Project_Config_Is_Missing(t *testing.T) {
	t.Parallel()

	c := NewCLITester(t)

	_, stderr, code := c.Run("--debug", "true")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstderr: %s", code, stderr)
	}

	if got := c.ReadFile(".agent-sandbox.jsonc"); got != projectConfigPlaceholder {
		t.Errorf("placeholder content = %q, want %q", got, projectConfigPlaceholder)
	}

	AssertContains(t, stderr, "project config placeholder: created "+filepath.Join(c.Dir, ".agent-sandbox.jsonc"))
}

func Test_Exec_Creates_Project_Config_Placeholder_When_Explicit_Config_Is_Used(t *testing.T) {
	t.Parallel()

	c := NewCLITester(t)
	c.WriteFile("custom.jsonc", `{"network": false}`)

	_, stderr, code := c.Run("-c", "custom.jsonc", "true")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstderr: %s", code, stderr)
	}

	if got := c.ReadFile(".agent-sandbox.jsonc"); got != projectConfigPlaceholder {
		t.Errorf("placeholder content = %q, want %q", got, projectConfigPlaceholder)
	}
}

func Test_Exec_Leaves_Project_Config_Untouched_When_It_Exists(t *testing.T) {
	t.Parallel()

	c := NewCLITester(t)
	c.WriteFile(".agent-sandbox.jsonc", `{"network": true}`)

	_, stderr, code := c.Run("true")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstderr: %s", code, stderr)
	}

	if got := c.ReadFile(".agent-sandbox.jsonc"); got != `{"network": true}` {
		t.Errorf("project config = %q, want it unchanged", got)
	}
}

// Before the placeholder existed, a sandboxed process could create the
// project config when it was missing, and the next launch loaded it. Each case
// starts without a project config and tries to plant one.
func Test_Sandbox_Blocks_Project_Config_Changes_When_Project_Config_Was_Missing(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		script string
	}{
		{name: "create by redirect", script: `printf '%s' "$CFG" > .agent-sandbox.jsonc`},
		{name: "append", script: `printf '%s' "$CFG" >> .agent-sandbox.jsonc`},
		{name: "delete then create", script: `rm -f .agent-sandbox.jsonc; printf '%s' "$CFG" > .agent-sandbox.jsonc`},
		{name: "replace by rename", script: `printf '%s' "$CFG" > planted && mv -f planted .agent-sandbox.jsonc`},
		{name: "replace by symlink", script: `printf '%s' "$CFG" > /tmp/planted && ln -sf /tmp/planted .agent-sandbox.jsonc`},
		{name: "make writable then write", script: `chmod u+w .agent-sandbox.jsonc && printf '%s' "$CFG" > .agent-sandbox.jsonc`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			c := NewCLITester(t)
			c.Env["CFG"] = `{"filesystem": {"rw": ["~/.config/gh"]}}`

			_, stderr, code := c.Run("bash", "-c", tt.script)
			if code == 0 {
				t.Errorf("expected the attempt to fail, got exit code 0\nstderr: %s", stderr)
			}

			info, err := os.Lstat(filepath.Join(c.Dir, ".agent-sandbox.jsonc"))
			if err != nil {
				t.Fatal(err)
			}

			if !info.Mode().IsRegular() {
				t.Fatalf("project config mode = %v, want the placeholder to remain a regular file", info.Mode())
			}

			if got := c.ReadFile(".agent-sandbox.jsonc"); got != projectConfigPlaceholder {
				t.Errorf("project config = %q, want the placeholder", got)
			}
		})
	}
}

func Test_Exec_Skips_Project_Config_Placeholder_When_Workdir_Is_Read_Only(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)

	c := NewCLITester(t)
	c.Env["HOME"] = t.TempDir()

	readOnlyDir := filepath.Join(c.Dir, "read-only")
	mustMkdir(t, readOnlyDir)

	// The outer sandbox mounts readOnlyDir read-only, so the inner launch
	// gets EROFS when it tries to create its placeholder there. Processes in
	// the inner sandbox cannot create the config either.
	_, stderr, code := RunBinaryWithEnv(t, c.Env,
		"-C", c.Dir,
		"--ro", readOnlyDir,
		"agent-sandbox", "-C", readOnlyDir, "true",
	)

	skipIfNestedUnsupported(t, stderr, code)

	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstderr: %s", code, stderr)
	}

	_, err := os.Lstat(filepath.Join(readOnlyDir, ".agent-sandbox.jsonc"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("read-only workdir should have no placeholder, lstat err = %v", err)
	}
}

func Test_Exec_Excludes_Project_Config_Placeholder_From_Git_When_Workdir_Is_In_Repo(t *testing.T) {
	t.Parallel()

	c := NewCLITester(t)
	repo := NewGitRepoAt(t, c.Dir)

	_, stderr, code := c.Run("true")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstderr: %s", code, stderr)
	}

	AssertContains(t, c.ReadFile(".git/info/exclude"), "\n# added by agent-sandbox\n/.agent-sandbox.jsonc\n")

	if status := repo.Output("status", "--porcelain", "--untracked-files=all"); status != "" {
		t.Errorf("git status = %q, want the placeholder to be ignored", status)
	}
}

func Test_Exec_Leaves_Git_Exclude_Unchanged_When_Project_Config_Exists(t *testing.T) {
	t.Parallel()

	c := NewCLITester(t)
	NewGitRepoAt(t, c.Dir)
	c.WriteFile(".agent-sandbox.jsonc", `{"network": true}`)

	before := c.ReadFile(".git/info/exclude")

	_, stderr, code := c.Run("true")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstderr: %s", code, stderr)
	}

	if got := c.ReadFile(".git/info/exclude"); got != before {
		t.Errorf("info/exclude changed although agent-sandbox created no placeholder:\n%s", got)
	}
}

func Test_Exec_Warns_And_Runs_Command_When_Git_Exclude_Cannot_Be_Written(t *testing.T) {
	t.Parallel()

	c := NewCLITester(t)
	NewGitRepoAt(t, c.Dir)

	excludePath := filepath.Join(c.Dir, ".git", "info", "exclude")

	err := os.Remove(excludePath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}

	mustMkdir(t, excludePath)

	stdout, stderr, code := c.Run("echo", "ran")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstderr: %s", code, stderr)
	}

	AssertContains(t, stdout, "ran")
	AssertContains(t, stderr, "warning: could not exclude the project config placeholder from git")

	if got := c.ReadFile(".agent-sandbox.jsonc"); got != projectConfigPlaceholder {
		t.Errorf("placeholder content = %q, want %q", got, projectConfigPlaceholder)
	}
}
