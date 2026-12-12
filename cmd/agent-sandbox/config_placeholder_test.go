package main

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func Test_CreateProjectConfigPlaceholder_Creates_File_When_Project_Config_Is_Missing(t *testing.T) {
	t.Parallel()

	workDir := t.TempDir()

	var debugOutput bytes.Buffer

	created, err := createProjectConfigPlaceholder(workDir, NewDebugLogger(&debugOutput))
	if err != nil {
		t.Fatalf("createProjectConfigPlaceholder: %v", err)
	}

	if !created {
		t.Fatal("created = false, want true")
	}

	path := filepath.Join(workDir, ".agent-sandbox.jsonc")

	got := mustReadFile(t, path)
	if got != projectConfigPlaceholder {
		t.Errorf("placeholder content = %q, want %q", got, projectConfigPlaceholder)
	}

	// The placeholder is one comment line that explains it, followed by an
	// empty config.
	comment, rest, _ := strings.Cut(got, "\n")
	if !strings.HasPrefix(comment, "// agent-sandbox placeholder: ") || !strings.Contains(comment, "You may edit it.") {
		t.Errorf("placeholder comment line = %q, want an agent-sandbox placeholder note", comment)
	}

	if rest != "{}\n" {
		t.Errorf("placeholder body = %q, want %q", rest, "{}\n")
	}

	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}

	wantMode := fs.FileMode(0o644) &^ processUmask(t)
	if info.Mode() != wantMode {
		t.Errorf("placeholder mode = %v, want %v", info.Mode(), wantMode)
	}

	AssertContains(t, debugOutput.String(), "project config placeholder: created "+path)
}

func Test_CreateProjectConfigPlaceholder_Leaves_Path_Untouched_When_Something_Exists_There(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		setup func(t *testing.T, path string)
		check func(t *testing.T, path string)
	}{
		{
			name: "regular file",
			setup: func(t *testing.T, path string) {
				t.Helper()

				mustWriteFile(t, path, `{"network": false}`)

				err := os.Chmod(path, 0o600)
				if err != nil {
					t.Fatal(err)
				}
			},
			check: func(t *testing.T, path string) {
				t.Helper()

				if got := mustReadFile(t, path); got != `{"network": false}` {
					t.Errorf("content = %q, want the original config", got)
				}

				info, err := os.Lstat(path)
				if err != nil {
					t.Fatal(err)
				}

				if info.Mode() != 0o600 {
					t.Errorf("mode = %v, want -rw-------", info.Mode())
				}
			},
		},
		{
			name: "dangling symlink",
			setup: func(t *testing.T, path string) {
				t.Helper()

				err := os.Symlink(filepath.Join(filepath.Dir(path), "missing-target.jsonc"), path)
				if err != nil {
					t.Fatal(err)
				}
			},
			check: func(t *testing.T, path string) {
				t.Helper()

				info, err := os.Lstat(path)
				if err != nil {
					t.Fatal(err)
				}

				if info.Mode()&fs.ModeSymlink == 0 {
					t.Errorf("mode = %v, want the symlink to remain", info.Mode())
				}

				_, err = os.Stat(filepath.Join(filepath.Dir(path), "missing-target.jsonc"))
				if !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("symlink target should not have been created, stat err = %v", err)
				}
			},
		},
		{
			name: "directory",
			setup: func(t *testing.T, path string) {
				t.Helper()

				mustMkdir(t, path)
			},
			check: func(t *testing.T, path string) {
				t.Helper()

				info, err := os.Lstat(path)
				if err != nil {
					t.Fatal(err)
				}

				if !info.IsDir() {
					t.Errorf("mode = %v, want the directory to remain", info.Mode())
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			workDir := t.TempDir()
			path := filepath.Join(workDir, ".agent-sandbox.jsonc")
			tt.setup(t, path)

			created, err := createProjectConfigPlaceholder(workDir, nil)
			if err != nil {
				t.Fatalf("createProjectConfigPlaceholder: %v", err)
			}

			if created {
				t.Error("created = true, want false")
			}

			tt.check(t, path)
		})
	}
}

func Test_CreateProjectConfigPlaceholder_Skips_When_Workdir_Is_Not_Writable_And_Owned_By_Another_User(t *testing.T) {
	t.Parallel()

	// The root directory is the one unwritable directory owned by someone
	// else that every test environment has.
	workDir := string(filepath.Separator)

	info, err := os.Stat(workDir)
	if err != nil {
		t.Fatal(err)
	}

	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid == uint32(os.Getuid()) || syscall.Access(workDir, 0o2) == nil {
		t.Skip("test requires a root directory that the test user neither owns nor can write")
	}

	path := filepath.Join(workDir, ".agent-sandbox.jsonc")

	_, err = os.Lstat(path)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Skipf("test requires %s to be missing (lstat err = %v)", path, err)
	}

	var debugOutput bytes.Buffer

	created, err := createProjectConfigPlaceholder(workDir, NewDebugLogger(&debugOutput))
	if err != nil {
		t.Fatalf("createProjectConfigPlaceholder: %v", err)
	}

	if created {
		t.Error("created = true, want false")
	}

	AssertContains(t, debugOutput.String(), "project config placeholder: skipped")
}

func Test_CreateProjectConfigPlaceholder_Returns_Error_When_Workdir_Is_Not_Writable_But_Owned_By_User(t *testing.T) {
	t.Parallel()

	if os.Getuid() == 0 {
		t.Skip("root can create files in directories without write permission")
	}

	workDir := t.TempDir()

	err := os.Chmod(workDir, 0o555)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		_ = os.Chmod(workDir, 0o755)
	})

	created, err := createProjectConfigPlaceholder(workDir, nil)
	if err == nil {
		t.Fatal("expected an error for a read-only directory the user owns, got nil")
	}

	if created {
		t.Error("created = true, want false")
	}

	AssertContains(t, err.Error(), "a sandboxed process could make it writable")

	_, statErr := os.Lstat(filepath.Join(workDir, ".agent-sandbox.jsonc"))
	if !errors.Is(statErr, fs.ErrNotExist) {
		t.Errorf("placeholder should not exist, lstat err = %v", statErr)
	}
}

func Test_CreateProjectConfigPlaceholder_Returns_Error_When_Workdir_Does_Not_Exist(t *testing.T) {
	t.Parallel()

	workDir := filepath.Join(t.TempDir(), "missing")

	_, err := createProjectConfigPlaceholder(workDir, nil)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("error = %v, want a not-exist error", err)
	}
}

func Test_LoadConfig_Returns_Defaults_When_Project_Config_Is_The_Placeholder(t *testing.T) {
	t.Parallel()

	workDir := t.TempDir()
	mustWriteFile(t, filepath.Join(workDir, ".agent-sandbox.jsonc"), projectConfigPlaceholder)

	got, err := LoadConfig(LoadConfigInput{
		WorkDirOverride: workDir,
		EnvVars:         map[string]string{"XDG_CONFIG_HOME": t.TempDir()},
	})
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}

	want := Config{Network: boolPtr(true), Docker: boolPtr(false), Commands: defaultCommands()}
	if diff := cmp.Diff(want, got, cmpConfig); diff != "" {
		t.Errorf("Config mismatch (-want +got):\n%s", diff)
	}
}

func Test_ExcludeProjectConfigPlaceholderFromGit_Adds_Anchored_Entry_When_Workdir_Is_Repo_Root(t *testing.T) {
	t.Parallel()

	repo := NewGitRepoAt(t, t.TempDir())
	mustWriteFile(t, filepath.Join(repo.Dir, ".agent-sandbox.jsonc"), projectConfigPlaceholder)

	err := excludeProjectConfigPlaceholderFromGit(t.Context(), repo.Dir, gitTestEnv(t), nil)
	if err != nil {
		t.Fatalf("excludeProjectConfigPlaceholderFromGit: %v", err)
	}

	exclude := mustReadFile(t, filepath.Join(repo.Dir, ".git", "info", "exclude"))
	if !strings.HasSuffix(exclude, "\n# added by agent-sandbox\n/.agent-sandbox.jsonc\n") {
		t.Errorf("info/exclude does not end with the marked entry:\n%s", exclude)
	}

	if status := repo.Output("status", "--porcelain", "--untracked-files=all"); status != "" {
		t.Errorf("git status = %q, want the placeholder to be ignored", status)
	}
}

func Test_ExcludeProjectConfigPlaceholderFromGit_Anchors_Entry_To_Subdirectory_When_Workdir_Is_Below_Repo_Root(t *testing.T) {
	t.Parallel()

	repo := NewGitRepoAt(t, t.TempDir())

	// The brackets would be a wildcard in a gitignore pattern unless escaped.
	subDir := filepath.Join(repo.Dir, "sub", "d ir[1]")
	mustMkdir(t, subDir)
	mustWriteFile(t, filepath.Join(subDir, ".agent-sandbox.jsonc"), projectConfigPlaceholder)

	err := excludeProjectConfigPlaceholderFromGit(t.Context(), subDir, gitTestEnv(t), nil)
	if err != nil {
		t.Fatalf("excludeProjectConfigPlaceholderFromGit: %v", err)
	}

	exclude := mustReadFile(t, filepath.Join(repo.Dir, ".git", "info", "exclude"))
	AssertContains(t, exclude, "\n# added by agent-sandbox\n/sub/d ir\\[1]/.agent-sandbox.jsonc\n")

	if status := repo.Output("status", "--porcelain", "--untracked-files=all"); status != "" {
		t.Errorf("git status = %q, want the placeholder to be ignored", status)
	}

	// The anchored entry does not hide a project config in another directory.
	mustWriteFile(t, filepath.Join(repo.Dir, ".agent-sandbox.jsonc"), "{}")

	if status := repo.Output("status", "--porcelain", "--untracked-files=all"); status != "?? .agent-sandbox.jsonc\n" {
		t.Errorf("git status = %q, want only the root project config as untracked", status)
	}
}

func Test_ExcludeProjectConfigPlaceholderFromGit_Writes_Common_Exclude_When_Workdir_Is_Linked_Worktree(t *testing.T) {
	t.Parallel()

	mainRepo := NewGitRepoAt(t, t.TempDir())
	mainRepo.WriteFile("README.md", "initial content")
	mainRepo.Commit("initial commit")

	worktreeDir := filepath.Join(t.TempDir(), "wt")
	mainRepo.AddWorktree(worktreeDir, "feature")

	workDir := filepath.Join(worktreeDir, "deep")
	mustMkdir(t, workDir)
	mustWriteFile(t, filepath.Join(workDir, ".agent-sandbox.jsonc"), projectConfigPlaceholder)

	err := excludeProjectConfigPlaceholderFromGit(t.Context(), workDir, gitTestEnv(t), nil)
	if err != nil {
		t.Fatalf("excludeProjectConfigPlaceholderFromGit: %v", err)
	}

	// Git reads info/exclude only from the common git directory, which is the
	// main repository's .git, not from the worktree's own git directory.
	exclude := mustReadFile(t, filepath.Join(mainRepo.Dir, ".git", "info", "exclude"))
	AssertContains(t, exclude, "\n# added by agent-sandbox\n/deep/.agent-sandbox.jsonc\n")

	_, err = os.Lstat(filepath.Join(mainRepo.Dir, ".git", "worktrees", "wt", "info", "exclude"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("worktree git directory should have no info/exclude, lstat err = %v", err)
	}

	worktree := &GitRepo{t: t, Dir: worktreeDir}
	if status := worktree.Output("status", "--porcelain", "--untracked-files=all"); status != "" {
		t.Errorf("git status in worktree = %q, want the placeholder to be ignored", status)
	}
}

func Test_ExcludeProjectConfigPlaceholderFromGit_Adds_Entry_Once_When_Called_Repeatedly(t *testing.T) {
	t.Parallel()

	repo := NewGitRepoAt(t, t.TempDir())

	for range 2 {
		err := excludeProjectConfigPlaceholderFromGit(t.Context(), repo.Dir, gitTestEnv(t), nil)
		if err != nil {
			t.Fatalf("excludeProjectConfigPlaceholderFromGit: %v", err)
		}
	}

	exclude := mustReadFile(t, filepath.Join(repo.Dir, ".git", "info", "exclude"))
	if n := strings.Count(exclude, "/.agent-sandbox.jsonc\n"); n != 1 {
		t.Errorf("entry appears %d times, want 1:\n%s", n, exclude)
	}

	if n := strings.Count(exclude, "# added by agent-sandbox\n"); n != 1 {
		t.Errorf("marker appears %d times, want 1:\n%s", n, exclude)
	}
}

func Test_ExcludeProjectConfigPlaceholderFromGit_Leaves_Exclude_Unchanged_When_Entry_Exists(t *testing.T) {
	t.Parallel()

	repo := NewGitRepoAt(t, t.TempDir())
	excludePath := filepath.Join(repo.Dir, ".git", "info", "exclude")
	mustWriteFile(t, excludePath, "*.log\n/.agent-sandbox.jsonc\n")

	err := excludeProjectConfigPlaceholderFromGit(t.Context(), repo.Dir, gitTestEnv(t), nil)
	if err != nil {
		t.Fatalf("excludeProjectConfigPlaceholderFromGit: %v", err)
	}

	if got := mustReadFile(t, excludePath); got != "*.log\n/.agent-sandbox.jsonc\n" {
		t.Errorf("info/exclude = %q, want it unchanged", got)
	}
}

func Test_ExcludeProjectConfigPlaceholderFromGit_Starts_New_Line_When_Exclude_Lacks_Final_Newline(t *testing.T) {
	t.Parallel()

	repo := NewGitRepoAt(t, t.TempDir())
	excludePath := filepath.Join(repo.Dir, ".git", "info", "exclude")
	mustWriteFile(t, excludePath, "*.log")

	err := excludeProjectConfigPlaceholderFromGit(t.Context(), repo.Dir, gitTestEnv(t), nil)
	if err != nil {
		t.Fatalf("excludeProjectConfigPlaceholderFromGit: %v", err)
	}

	want := "*.log\n# added by agent-sandbox\n/.agent-sandbox.jsonc\n"
	if got := mustReadFile(t, excludePath); got != want {
		t.Errorf("info/exclude = %q, want %q", got, want)
	}
}

func Test_ExcludeProjectConfigPlaceholderFromGit_Creates_Exclude_When_Info_Directory_Is_Missing(t *testing.T) {
	t.Parallel()

	repo := NewGitRepoAt(t, t.TempDir())

	err := os.RemoveAll(filepath.Join(repo.Dir, ".git", "info"))
	if err != nil {
		t.Fatal(err)
	}

	err = excludeProjectConfigPlaceholderFromGit(t.Context(), repo.Dir, gitTestEnv(t), nil)
	if err != nil {
		t.Fatalf("excludeProjectConfigPlaceholderFromGit: %v", err)
	}

	want := "# added by agent-sandbox\n/.agent-sandbox.jsonc\n"
	if got := mustReadFile(t, filepath.Join(repo.Dir, ".git", "info", "exclude")); got != want {
		t.Errorf("info/exclude = %q, want %q", got, want)
	}
}

func Test_ExcludeProjectConfigPlaceholderFromGit_Skips_When_Placeholder_Path_Is_Tracked(t *testing.T) {
	t.Parallel()

	repo := NewGitRepoAt(t, t.TempDir())
	repo.WriteFile(".agent-sandbox.jsonc", `{"network": false}`)
	repo.Commit("add project config")

	// The user deleted the tracked config, so the next launch created a
	// placeholder in its place.
	mustWriteFile(t, filepath.Join(repo.Dir, ".agent-sandbox.jsonc"), projectConfigPlaceholder)

	excludePath := filepath.Join(repo.Dir, ".git", "info", "exclude")
	before := mustReadFile(t, excludePath)

	var debugOutput bytes.Buffer

	err := excludeProjectConfigPlaceholderFromGit(t.Context(), repo.Dir, gitTestEnv(t), NewDebugLogger(&debugOutput))
	if err != nil {
		t.Fatalf("excludeProjectConfigPlaceholderFromGit: %v", err)
	}

	if got := mustReadFile(t, excludePath); got != before {
		t.Errorf("info/exclude changed for a tracked file:\n%s", got)
	}

	AssertContains(t, debugOutput.String(), "git exclude: skipped, .agent-sandbox.jsonc is tracked")
}

func Test_ExcludeProjectConfigPlaceholderFromGit_Skips_When_Workdir_Is_Not_In_Work_Tree(t *testing.T) {
	t.Parallel()

	repo := NewGitRepoAt(t, t.TempDir())
	excludePath := filepath.Join(repo.Dir, ".git", "info", "exclude")
	before := mustReadFile(t, excludePath)

	tests := []struct {
		name    string
		workDir string
	}{
		{name: "outside any repository", workDir: t.TempDir()},
		{name: "inside the git directory", workDir: filepath.Join(repo.Dir, ".git")},
	}

	for _, tt := range tests {
		err := excludeProjectConfigPlaceholderFromGit(t.Context(), tt.workDir, gitTestEnv(t), nil)
		if err != nil {
			t.Errorf("%s: excludeProjectConfigPlaceholderFromGit: %v", tt.name, err)
		}
	}

	if got := mustReadFile(t, excludePath); got != before {
		t.Errorf("info/exclude changed:\n%s", got)
	}
}

func Test_ExcludeProjectConfigPlaceholderFromGit_Returns_Error_When_Exclude_Cannot_Be_Written(t *testing.T) {
	t.Parallel()

	repo := NewGitRepoAt(t, t.TempDir())
	excludePath := filepath.Join(repo.Dir, ".git", "info", "exclude")

	err := os.Remove(excludePath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}

	mustMkdir(t, excludePath)

	err = excludeProjectConfigPlaceholderFromGit(t.Context(), repo.Dir, gitTestEnv(t), nil)
	if err == nil {
		t.Fatal("expected an error when info/exclude is a directory, got nil")
	}

	AssertContains(t, err.Error(), excludePath)
}

// processUmask reads the umask from /proc so the test does not have to
// change it, which would race with parallel tests that create files.
func processUmask(t *testing.T) fs.FileMode {
	t.Helper()

	for line := range strings.Lines(mustReadFile(t, "/proc/self/status")) {
		value, ok := strings.CutPrefix(line, "Umask:")
		if !ok {
			continue
		}

		umask, err := strconv.ParseUint(strings.TrimSpace(value), 8, 32)
		if err != nil {
			t.Fatalf("parsing umask %q: %v", value, err)
		}

		return fs.FileMode(umask)
	}

	t.Fatal("no Umask line in /proc/self/status")

	return 0
}

// gitTestEnv returns the environment for git calls made by the code under
// test. It keeps PATH so git is found and uses an empty HOME so the user's
// global git config does not affect the result.
func gitTestEnv(t *testing.T) map[string]string {
	t.Helper()

	return map[string]string{
		"HOME":                t.TempDir(),
		"PATH":                os.Getenv("PATH"),
		"GIT_CONFIG_NOSYSTEM": "1",
	}
}
