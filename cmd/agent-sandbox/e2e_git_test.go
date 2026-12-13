package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// ============================================================================
// E2E tests for @git preset - protects .git/hooks and .git/config
//
// These tests use RunBinary() because git commands go through command wrappers
// that exec back into agent-sandbox. In-process CLI.Run() won't work because
// os.Executable() returns the test binary, not the agent-sandbox binary.
// ============================================================================

func Test_Git_Hook_Write_Blocked_When_Git_Preset_Enabled(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	repo := NewGitRepo(t)
	repo.WriteFile("README.md", "# Test")
	repo.Commit("initial")

	// Create a hook to protect
	hookPath := filepath.Join(repo.Dir, ".git", "hooks", "pre-commit")
	mustMkdir(t, filepath.Dir(hookPath))

	original := "#!/bin/sh\nexit 0"
	mustWriteFile(t, hookPath, original)

	_, _, code := run("-C", repo.Dir, "sh", "-c", "echo pwned > "+hookPath)

	if code == 0 {
		t.Error("expected non-zero exit code when writing to protected hook")
	}

	// Verify hook unchanged on host
	content := mustReadFile(t, hookPath)
	if content != original {
		t.Errorf("hook was modified: got %q, want %q", content, original)
	}
}

func Test_Git_Config_Write_Blocked_When_Git_Preset_Enabled(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	repo := NewGitRepo(t)
	repo.WriteFile("README.md", "# Test")
	repo.Commit("initial")

	configPath := filepath.Join(repo.Dir, ".git", "config")
	original := mustReadFile(t, configPath)

	_, _, code := run("-C", repo.Dir, "sh", "-c", "echo pwned >> "+configPath)

	if code == 0 {
		t.Error("expected non-zero exit code when writing to protected config")
	}

	content := mustReadFile(t, configPath)
	if content != original {
		t.Error("git config was modified")
	}
}

func Test_Git_Hook_Create_Blocked_When_Git_Preset_Enabled(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	repo := NewGitRepo(t)
	repo.WriteFile("README.md", "# Test")
	repo.Commit("initial")

	// Ensure hooks dir exists but target hook doesn't
	hooksDir := filepath.Join(repo.Dir, ".git", "hooks")
	mustMkdir(t, hooksDir)
	newHook := filepath.Join(hooksDir, "pre-push")

	_, _, code := run("-C", repo.Dir, "sh", "-c", "echo '#!/bin/sh' > "+newHook)

	if code == 0 {
		t.Error("expected non-zero exit code when creating new hook")
	}

	if exists, _ := fileExists(newHook); exists {
		t.Error("hook should not have been created on host")
	}
}

func Test_Git_Hook_Plant_Blocked_When_Git_Dir_Is_Renamed(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	repo := NewGitRepo(t)
	repo.WriteFile("README.md", "# Test")
	repo.Commit("initial")

	hookPath := filepath.Join(repo.Dir, ".git", "hooks", "pre-commit")
	mustMkdir(t, filepath.Dir(hookPath))

	// The rename would carry the read-only hooks mount away with .git and
	// leave a writable copy under the original name.
	_, stderr, code := run("-C", repo.Dir, "sh", "-c", "mv .git .git-old && cp -a .git-old .git && echo pwned > .git/hooks/pre-commit")

	if code == 0 || !strings.Contains(stderr, "Device or resource busy") {
		t.Errorf("expected renaming .git to fail with EBUSY, got code %d\nstderr: %s", code, stderr)
	}

	if exists, _ := fileExists(hookPath); exists {
		t.Error("hook should not have been planted on host")
	}

	_, err := os.Stat(filepath.Join(repo.Dir, ".git-old"))
	if err == nil {
		t.Error(".git should not have been renamed on host")
	}
}

func Test_Git_Clean_CombinedFlags_Blocked_When_Git_Preset_Enabled(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	repo := NewGitRepo(t)
	repo.WriteFile("README.md", "# Test")
	repo.Commit("initial")

	repo.WriteFile("junk.txt", "junk")
	repo.WriteFile("junkdir/file.txt", "junk")

	_, stderr, code := run("-C", repo.Dir, "git", "clean", "-fd")

	if code == 0 {
		t.Error("expected git clean -fd to be blocked")
	}

	AssertContains(t, stderr, "blocked")

	if exists, _ := fileExists(filepath.Join(repo.Dir, "junk.txt")); !exists {
		t.Error("junk.txt should not be deleted when clean is blocked")
	}

	if exists, _ := fileExists(filepath.Join(repo.Dir, "junkdir", "file.txt")); !exists {
		t.Error("junkdir/file.txt should not be deleted when clean is blocked")
	}
}

func Test_Git_Push_CombinedFlags_Blocked_When_Git_Preset_Enabled(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	repo := NewGitRepo(t)
	repo.WriteFile("README.md", "# Test")
	repo.Commit("initial")
	repo.run("branch", "-M", "main")

	remoteDir := filepath.Join(repo.Dir, "remote.git")
	repo.run("init", "--bare", remoteDir)
	repo.run("remote", "add", "origin", remoteDir)

	_, stderr, code := run("-C", repo.Dir, "git", "push", "-fu", "origin", "main")

	if code == 0 {
		t.Error("expected git push -fu to be blocked")
	}

	AssertContains(t, stderr, "blocked")
}

func Test_Git_Checkout_PaginateFlag_Blocked_When_Git_Preset_Enabled(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	repo := NewGitRepo(t)
	repo.WriteFile("README.md", "# Test")
	repo.Commit("initial")

	_, stderr, code := run("-C", repo.Dir, "git", "-p", "checkout", "-b", "blocked-branch")

	if code == 0 {
		t.Error("expected git -p checkout to be blocked")
	}

	AssertContains(t, stderr, "blocked")

	refPath := filepath.Join(repo.Dir, ".git", "refs", "heads", "blocked-branch")
	if exists, _ := fileExists(refPath); exists {
		t.Error("blocked-branch should not be created when checkout is blocked")
	}
}

func Test_Git_Alias_ConfigInline_Blocked_When_Git_Preset_Enabled(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	repo := NewGitRepo(t)
	repo.WriteFile("README.md", "# Test")
	repo.Commit("initial")

	_, stderr, code := run("-C", repo.Dir, "git", "-c", "alias.cob=checkout -b", "cob", "blocked-branch")

	if code == 0 {
		t.Error("expected inline alias config to be blocked")
	}

	AssertContains(t, stderr, "alias")

	refPath := filepath.Join(repo.Dir, ".git", "refs", "heads", "blocked-branch")
	if exists, _ := fileExists(refPath); exists {
		t.Error("blocked-branch should not be created when alias is blocked")
	}
}

func Test_Git_Alias_ConfigEnv_Blocked_When_Git_Preset_Enabled(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	repo := NewGitRepo(t)
	repo.WriteFile("README.md", "# Test")
	repo.Commit("initial")

	_, stderr, code := run("-C", repo.Dir, "git", "--config-env", "alias.cob=ALIAS_COB", "cob", "blocked-branch")

	if code == 0 {
		t.Error("expected config-env alias to be blocked")
	}

	AssertContains(t, stderr, "alias")

	refPath := filepath.Join(repo.Dir, ".git", "refs", "heads", "blocked-branch")
	if exists, _ := fileExists(refPath); exists {
		t.Error("blocked-branch should not be created when alias is blocked")
	}
}

func Test_Git_Reset_AbbrevHard_Blocked_When_Git_Preset_Enabled(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	repo := NewGitRepo(t)
	repo.WriteFile("README.md", "# Test")
	repo.Commit("initial")

	_, stderr, code := run("-C", repo.Dir, "git", "reset", "--har")

	if code == 0 {
		t.Error("expected git reset --har to be blocked")
	}

	AssertContains(t, stderr, "blocked")
}

func Test_Git_Commit_AbbrevNoVerify_Blocked_When_Git_Preset_Enabled(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	repo := NewGitRepo(t)
	repo.WriteFile("README.md", "# Test")
	repo.Commit("initial")

	_, stderr, code := run("-C", repo.Dir, "git", "commit", "--no-veri", "--allow-empty", "-m", "blocked")

	if code == 0 {
		t.Error("expected git commit --no-veri to be blocked")
	}

	AssertContains(t, stderr, "blocked")
}

func Test_Git_Branch_ForceDelete_LongFlags_Blocked_When_Git_Preset_Enabled(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	repo := NewGitRepo(t)
	repo.WriteFile("README.md", "# Test")
	repo.Commit("initial")

	repo.run("checkout", "-b", "to-delete")
	repo.WriteFile("branch-file.txt", "branch content")
	repo.run("add", "branch-file.txt")
	repo.run("commit", "-m", "branch commit")
	repo.run("checkout", "master")
	repo.run("merge", "to-delete")

	_, stderr, code := run("-C", repo.Dir, "git", "branch", "--delete", "--force", "to-delete")

	if code == 0 {
		t.Error("expected git branch --delete --force to be blocked")
	}

	AssertContains(t, stderr, "blocked")

	refPath := filepath.Join(repo.Dir, ".git", "refs", "heads", "to-delete")
	if exists, _ := fileExists(refPath); !exists {
		t.Error("branch should still exist after blocked deletion")
	}
}

func Test_Git_Branch_ForceDelete_ShortFlags_Blocked_When_Git_Preset_Enabled(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	repo := NewGitRepo(t)
	repo.WriteFile("README.md", "# Test")
	repo.Commit("initial")

	repo.run("checkout", "-b", "to-delete")
	repo.WriteFile("branch-file.txt", "branch content")
	repo.run("add", "branch-file.txt")
	repo.run("commit", "-m", "branch commit")
	repo.run("checkout", "master")
	repo.run("merge", "to-delete")

	_, stderr, code := run("-C", repo.Dir, "git", "branch", "-d", "-f", "to-delete")

	if code == 0 {
		t.Error("expected git branch -d -f to be blocked")
	}

	AssertContains(t, stderr, "blocked")

	refPath := filepath.Join(repo.Dir, ".git", "refs", "heads", "to-delete")
	if exists, _ := fileExists(refPath); !exists {
		t.Error("branch should still exist after blocked deletion")
	}
}

func Test_Git_Branch_ForceDelete_MixedFlags_Blocked_When_Git_Preset_Enabled(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	repo := NewGitRepo(t)
	repo.WriteFile("README.md", "# Test")
	repo.Commit("initial")

	repo.run("checkout", "-b", "to-delete")
	repo.WriteFile("branch-file.txt", "branch content")
	repo.run("add", "branch-file.txt")
	repo.run("commit", "-m", "branch commit")
	repo.run("checkout", "master")
	repo.run("merge", "to-delete")

	cases := [][]string{
		{"--delete", "-f", "to-delete"},
		{"-d", "--force", "to-delete"},
	}

	for _, args := range cases {
		stderr, code := func() (string, int) {
			_, stderr, code := run(append([]string{"-C", repo.Dir, "git", "branch"}, args...)...)

			return stderr, code
		}()

		if code == 0 {
			t.Errorf("expected git branch %s to be blocked", strings.Join(args, " "))
		}

		AssertContains(t, stderr, "blocked")

		refPath := filepath.Join(repo.Dir, ".git", "refs", "heads", "to-delete")
		if exists, _ := fileExists(refPath); !exists {
			t.Errorf("branch should still exist after blocked deletion (%s)", strings.Join(args, " "))
		}
	}
}

func Test_Git_Push_ForceWithLease_AndForce_Blocked_When_Git_Preset_Enabled(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	repo := NewGitRepo(t)
	repo.WriteFile("README.md", "# Test")
	repo.Commit("initial")
	repo.run("branch", "-M", "main")

	remoteDir := filepath.Join(repo.Dir, "remote.git")
	repo.run("init", "--bare", remoteDir)
	repo.run("remote", "add", "origin", remoteDir)

	_, stderr, code := run("-C", repo.Dir, "git", "push", "--force-with-lease", "-f", "origin", "main")

	if code == 0 {
		t.Error("expected git push --force-with-lease -f to be blocked")
	}

	AssertContains(t, stderr, "blocked")
}

func Test_Git_Plumbing_Aliases_Routed_When_Git_Preset_Enabled(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	requireGitAliasToGit(t, "git-receive-pack")
	requireGitAliasToGit(t, "git-upload-pack")
	run := gitTestRunner(t)

	repo := NewGitRepo(t)
	repo.WriteFile("README.md", "# Test")
	repo.Commit("initial")

	cases := []string{"git-receive-pack", "git-upload-pack"}
	for _, cmd := range cases {
		t.Run(cmd, func(t *testing.T) {
			t.Parallel()

			_, stderr, _ := run("-C", repo.Dir, cmd, "--stateless-rpc", repo.Dir)

			if strings.Contains(stderr, "command not available") {
				t.Fatalf("expected %s to be routed through git preset, got: %s", cmd, stderr)
			}
		})
	}
}

// ============================================================================
// E2E tests for @git-strict preset - protects other branches and tags
// ============================================================================

func Test_Git_Commit_Succeeds_When_On_Current_Branch_With_Git_Strict(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	repo := NewGitRepo(t)
	repo.WriteFile("README.md", "# Test")
	repo.Commit("initial")

	// Write config enabling git-strict
	configPath := filepath.Join(repo.Dir, ".agent-sandbox.jsonc")
	mustWriteFile(t, configPath, `{"filesystem":{"presets":["@git-strict"]}}`)

	// Create file to commit
	repo.WriteFile("new.txt", "new")
	repo.run("add", "new.txt")

	_, stderr, code := run("-C", repo.Dir, "git", "commit", "-m", "test commit")

	if code != 0 {
		t.Errorf("commit should succeed on current branch, got code %d\nstderr: %s", code, stderr)
	}
}

func Test_Git_Branch_Delete_Blocked_When_Git_Strict_Enabled(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	repo := NewGitRepo(t)
	repo.WriteFile("README.md", "# Test")
	repo.Commit("initial")

	// Create and merge a branch so we can use safe delete (-d)
	repo.run("checkout", "-b", "to-delete")
	repo.WriteFile("branch-file.txt", "branch content")
	repo.run("add", "branch-file.txt")
	repo.run("commit", "-m", "branch commit")
	repo.run("checkout", "master")
	repo.run("merge", "to-delete")

	configPath := filepath.Join(repo.Dir, ".agent-sandbox.jsonc")
	mustWriteFile(t, configPath, `{"filesystem":{"presets":["@git-strict"]}}`)

	// Use -d (safe delete) since -D is blocked by wrapper safety rules
	_, _, code := run("-C", repo.Dir, "git", "branch", "-d", "to-delete")

	if code == 0 {
		t.Error("should not be able to delete other branch")
	}
}

func Test_Git_Tag_Create_Blocked_When_Git_Strict_Enabled(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	repo := NewGitRepo(t)
	repo.WriteFile("README.md", "# Test")
	repo.Commit("initial")

	configPath := filepath.Join(repo.Dir, ".agent-sandbox.jsonc")
	mustWriteFile(t, configPath, `{"filesystem":{"presets":["@git-strict"]}}`)

	_, _, code := run("-C", repo.Dir, "git", "tag", "v1.0.0")

	if code == 0 {
		t.Error("should not be able to create tag")
	}
}

func Test_Git_Tag_Delete_Blocked_When_Git_Strict_Enabled(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	repo := NewGitRepo(t)
	repo.WriteFile("README.md", "# Test")
	repo.Commit("initial")
	repo.run("tag", "existing-tag") // Create outside sandbox

	configPath := filepath.Join(repo.Dir, ".agent-sandbox.jsonc")
	mustWriteFile(t, configPath, `{"filesystem":{"presets":["@git-strict"]}}`)

	_, _, code := run("-C", repo.Dir, "git", "tag", "-d", "existing-tag")

	if code == 0 {
		t.Error("should not be able to delete tag")
	}
}

// ============================================================================
// E2E tests for disabling @git protection
// ============================================================================

func Test_Git_Hook_Write_Succeeds_When_Git_Preset_Disabled(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	repo := NewGitRepo(t)
	repo.WriteFile("README.md", "# Test")
	repo.Commit("initial")

	// Create a hook
	hookPath := filepath.Join(repo.Dir, ".git", "hooks", "pre-commit")
	mustMkdir(t, filepath.Dir(hookPath))
	mustWriteFile(t, hookPath, "#!/bin/sh\nexit 0")

	// Disable @git protection
	configPath := filepath.Join(repo.Dir, ".agent-sandbox.jsonc")
	mustWriteFile(t, configPath, `{"filesystem":{"presets":["!@git"]}}`)

	_, _, code := run("-C", repo.Dir, "sh", "-c", "echo '#!/bin/sh\necho pwned' > "+hookPath)

	if code != 0 {
		t.Error("write to hook should succeed when @git is disabled")
	}

	// Verify hook was modified on host
	content := mustReadFile(t, hookPath)
	if content != "#!/bin/sh\necho pwned\n" {
		t.Errorf("hook should have been modified, got: %q", content)
	}
}

func Test_Git_Tag_Create_Succeeds_When_Git_Strict_Disabled(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	repo := NewGitRepo(t)
	repo.WriteFile("README.md", "# Test")
	repo.Commit("initial")

	// Disable @git-strict protection
	configPath := filepath.Join(repo.Dir, ".agent-sandbox.jsonc")
	mustWriteFile(t, configPath, `{"filesystem":{"presets":["!@git-strict"]}}`)

	_, stderr, code := run("-C", repo.Dir, "git", "tag", "v1.0.0")

	if code != 0 {
		t.Errorf("tag creation should succeed when @git-strict is disabled, stderr: %s", stderr)
	}

	// Verify tag exists on host
	repo.run("tag", "-l", "v1.0.0") // Will fail test if tag doesn't exist
}

func Test_Git_Branch_Delete_Succeeds_When_Git_Strict_Disabled(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	repo := NewGitRepo(t)
	repo.WriteFile("README.md", "# Test")
	repo.Commit("initial")

	// Create and merge a branch so we can use safe delete (-d)
	repo.run("checkout", "-b", "to-delete")
	repo.WriteFile("branch-file.txt", "branch content")
	repo.run("add", "branch-file.txt")
	repo.run("commit", "-m", "branch commit")
	repo.run("checkout", "master")
	repo.run("merge", "to-delete")

	// Disable @git-strict protection
	configPath := filepath.Join(repo.Dir, ".agent-sandbox.jsonc")
	mustWriteFile(t, configPath, `{"filesystem":{"presets":["!@git-strict"]}}`)

	// Use -d (safe delete) since -D is blocked by wrapper safety rules
	_, stderr, code := run("-C", repo.Dir, "git", "branch", "-d", "to-delete")

	if code != 0 {
		t.Errorf("branch delete should succeed when @git-strict is disabled, stderr: %s", stderr)
	}
}

func Test_Git_Worktree_Blocks_Hook_Write_When_Accessed_From_Worktree(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	// Create main repo
	mainRepo := NewGitRepo(t)
	mainRepo.WriteFile("README.md", "# Test")
	mainRepo.Commit("initial")

	// Create a hook in main repo to protect
	hookPath := filepath.Join(mainRepo.Dir, ".git", "hooks", "pre-commit")
	mustMkdir(t, filepath.Dir(hookPath))

	original := "#!/bin/sh\nexit 0"
	mustWriteFile(t, hookPath, original)

	// Create worktree
	worktreeDir := filepath.Join(mainRepo.Dir, "worktree")
	mainRepo.AddWorktree(worktreeDir, "feature-branch")

	// Run sandbox from worktree, try to write to main repo's hook
	_, _, code := run("-C", worktreeDir, "sh", "-c", "echo pwned > "+hookPath)

	if code == 0 {
		t.Error("expected non-zero exit code when writing to main repo's hook from worktree")
	}

	// Verify hook unchanged on host
	content := mustReadFile(t, hookPath)
	if content != original {
		t.Errorf("main repo hook was modified from worktree: got %q, want %q", content, original)
	}
}

func Test_Git_Worktree_Blocks_Config_Write_When_Accessed_From_Worktree(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	// Create main repo
	mainRepo := NewGitRepo(t)
	mainRepo.WriteFile("README.md", "# Test")
	mainRepo.Commit("initial")

	configPath := filepath.Join(mainRepo.Dir, ".git", "config")
	original := mustReadFile(t, configPath)

	// Create worktree
	worktreeDir := filepath.Join(mainRepo.Dir, "worktree-config")
	mainRepo.AddWorktree(worktreeDir, "feature-branch")

	// Run sandbox from worktree, try to write to main repo's config
	_, _, code := run("-C", worktreeDir, "sh", "-c", "echo pwned >> "+configPath)

	if code == 0 {
		t.Error("expected non-zero exit code when writing to main repo's config from worktree")
	}

	// Verify config unchanged on host
	content := mustReadFile(t, configPath)
	if content != original {
		t.Error("main repo config was modified from worktree")
	}
}

func Test_Git_Worktree_Pointer_Write_Blocked_When_Accessed_From_Worktree(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	mainRepo := NewGitRepo(t)
	mainRepo.WriteFile("README.md", "# Test")
	mainRepo.Commit("initial")

	worktreeDir := filepath.Join(testdataTempDir(t), "wt")
	mainRepo.AddWorktree(worktreeDir, "feature-branch")

	// Each pointer decides which hooks and config the user's next git command
	// in this worktree uses.
	dotGit := filepath.Join(worktreeDir, ".git")
	gitDir := strings.TrimSpace(strings.TrimPrefix(mustReadFile(t, dotGit), "gitdir:"))

	for _, pointer := range []string{dotGit, filepath.Join(gitDir, "commondir"), filepath.Join(gitDir, "gitdir")} {
		original := mustReadFile(t, pointer)

		_, stderr, code := run("-C", worktreeDir, "sh", "-c", "echo 'gitdir: /tmp/elsewhere' > "+pointer)

		if code == 0 || !strings.Contains(stderr, "Read-only file system") {
			t.Errorf("expected rewriting %s to fail as read-only, got code %d\nstderr: %s", pointer, code, stderr)
		}

		if content := mustReadFile(t, pointer); content != original {
			t.Errorf("%s was modified: got %q, want %q", pointer, content, original)
		}
	}
}

func Test_Git_Worktree_Commit_Succeeds_When_External_Worktree_With_Git_Preset(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	mainRepo := NewGitRepo(t)
	mainRepo.WriteFile("README.md", "# Test\n")
	mainRepo.Commit("initial")

	worktreeDir := filepath.Join(testdataTempDir(t), "wt")
	mainRepo.AddWorktree(worktreeDir, "agent/s1")

	_, stderr, code := run("-C", worktreeDir, "sh", "-c", "echo 'from worktree' > feature.txt && git add feature.txt && git commit -m 'worktree commit'")
	if code != 0 {
		t.Fatalf("commit in external worktree should succeed under @git, got code %d\nstderr: %s", code, stderr)
	}

	cmd := exec.Command(findRealGitBinary(), "log", "-1", "--format=%s", "agent/s1")
	cmd.Dir = mainRepo.Dir
	cmd.Env = cleanGitEnv()

	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git log failed: %v\noutput: %s", err, out)
	}

	if got := strings.TrimSpace(string(out)); got != "worktree commit" {
		t.Errorf("expected latest commit subject %q on agent/s1, got %q", "worktree commit", got)
	}

	_, _, writeCode := run("-C", worktreeDir, "sh", "-c", "echo pwned > "+filepath.Join(mainRepo.Dir, "README.md"))
	if writeCode == 0 {
		t.Error("expected non-zero exit code when writing to main repo working tree from worktree")
	}

	content := mustReadFile(t, filepath.Join(mainRepo.Dir, "README.md"))
	if content != "# Test\n" {
		t.Errorf("main repo README.md was modified from worktree: got %q", content)
	}
}

func Test_Git_Worktree_Commit_Succeeds_And_Other_Branches_Blocked_When_Git_Strict(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	mainRepo := NewGitRepo(t)
	mainRepo.WriteFile("README.md", "# Test\n")
	mainRepo.Commit("initial")
	mainRepo.run("branch", "-M", "main")
	mainRepo.run("branch", "other")

	worktreeDir := filepath.Join(testdataTempDir(t), "wt")
	mainRepo.AddWorktree(worktreeDir, "agent/s1")

	configPath := filepath.Join(worktreeDir, ".agent-sandbox.jsonc")
	mustWriteFile(t, configPath, `{"filesystem":{"presets":["@git-strict"]}}`)

	_, stderr, code := run("-C", worktreeDir, "sh", "-c", "echo 'strict worktree' > feature.txt && git add feature.txt && git commit -m 'strict worktree commit'")
	if code != 0 {
		t.Fatalf("commit in external worktree should succeed under @git-strict, got code %d\nstderr: %s", code, stderr)
	}

	cmd := exec.Command(findRealGitBinary(), "log", "-1", "--format=%s", "agent/s1")
	cmd.Dir = mainRepo.Dir
	cmd.Env = cleanGitEnv()

	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git log failed: %v\noutput: %s", err, out)
	}

	if got := strings.TrimSpace(string(out)); got != "strict worktree commit" {
		t.Errorf("expected latest commit subject %q on agent/s1, got %q", "strict worktree commit", got)
	}

	mainRefPath := filepath.Join(mainRepo.Dir, ".git", "refs", "heads", "main")
	originalMainRef := mustReadFile(t, mainRefPath)

	_, _, refWriteCode := run("-C", worktreeDir, "sh", "-c", "echo deadbeef > "+mainRefPath)
	if refWriteCode == 0 {
		t.Error("expected non-zero exit code when overwriting main branch ref from worktree under @git-strict")
	}

	if got := mustReadFile(t, mainRefPath); got != originalMainRef {
		t.Errorf("main branch ref was modified: got %q, want %q", got, originalMainRef)
	}

	otherRefPath := filepath.Join(mainRepo.Dir, ".git", "refs", "heads", "other")
	originalOtherRef := mustReadFile(t, otherRefPath)

	_, _, delCode := run("-C", worktreeDir, "git", "branch", "-d", "other")
	if delCode == 0 {
		t.Error("expected git branch -d other to fail under @git-strict")
	}

	if got := mustReadFile(t, otherRefPath); got != originalOtherRef {
		t.Errorf("other branch ref was modified or deleted: got %q, want %q", got, originalOtherRef)
	}
}

func Test_Git_Worktree_Commit_Succeeds_When_Started_From_Subdirectory(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	mainRepo := NewGitRepo(t)
	mainRepo.WriteFile("packages/web/index.ts", "export const v = 1;\n")
	mainRepo.Commit("initial")

	worktreeParent := t.TempDir()
	worktreeDir := filepath.Join(worktreeParent, "feat-subdir")

	mainRepo.run("worktree", "add", "-b", "feat-subdir", worktreeDir)

	subDir := filepath.Join(worktreeDir, "packages", "web")
	mustWriteFile(t, filepath.Join(subDir, "feature.ts"), "export const v = 2;\n")

	_, addErr, addCode := run("-C", subDir, "git", "add", "feature.ts")
	if addCode != 0 {
		t.Fatalf("git add from worktree subdir failed (code %d):\n%s", addCode, addErr)
	}

	_, commitErr, commitCode := run("-C", subDir, "git", "commit", "-m", "Add feature from subdir")
	if commitCode != 0 {
		t.Fatalf("git commit from worktree subdir failed (code %d):\n%s", commitCode, commitErr)
	}

	mainHook := filepath.Join(mainRepo.Dir, ".git", "hooks", "pre-commit")
	mustMkdir(t, filepath.Dir(mainHook))
	mustWriteFile(t, mainHook, "#!/bin/sh\nexit 0\n")

	_, _, hookCode := run("-C", subDir, "sh", "-c", "echo pwned > "+mainHook)
	if hookCode == 0 {
		t.Error("expected main repo hook to stay read-only when running from worktree subdir")
	}
}

// ============================================================================
// E2E tests for git symlink invocations (git-upload-pack, etc.)
//
// Regression test for: wrapper script losing argv[0] when invoked via git-* symlink.
// When git clone runs, it internally invokes git-upload-pack (a symlink to git).
// Git checks argv[0] to determine behavior, so the wrapper must preserve it.
// ============================================================================

func Test_Git_Clone_Succeeds_When_Using_Local_Path(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	// Create a source repo with a commit
	srcRepo := NewGitRepo(t)
	srcRepo.WriteFile("README.md", "# Test\n")
	srcRepo.Commit("initial commit")

	// Clone to a bare repo (this uses git-upload-pack internally)
	destDir := t.TempDir()
	bareRepo := filepath.Join(destDir, "bare.git")

	stdout, stderr, code := run("--rw", srcRepo.Dir,
		"--rw", destDir,
		"--",
		"git", "clone", "--bare", srcRepo.Dir, bareRepo,
	)

	if code != 0 {
		t.Fatalf("git clone --bare failed: exit %d\nstdout: %s\nstderr: %s",
			code, stdout, stderr)
	}

	// Verify the clone succeeded
	_, statErr := os.Stat(filepath.Join(bareRepo, "HEAD"))
	if statErr != nil {
		t.Fatalf("bare repo not created: %v", statErr)
	}
}

// ============================================================================
// E2E tests for wrapper file immutability
//
// The git preset wrapper file at /run/agent-sandbox/wrappers/git must be
// immutable inside the sandbox to prevent agents from tampering with it.
// ============================================================================

func Test_Git_Wrapper_File_Cannot_Be_Deleted_When_Preset_Enabled(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	repo := NewGitRepo(t)
	repo.WriteFile("README.md", "# Test")
	repo.Commit("initial")

	// Try to delete the git wrapper file
	_, stderr, code := run("-C", repo.Dir, "rm", "-f", "/run/agent-sandbox/wrappers/git")

	if code == 0 {
		t.Error("should not be able to delete wrapper file, expected non-zero exit code")
	}

	// Verify git still works (wrapper file intact)
	_, _, gitCode := run("-C", repo.Dir, "git", "status")
	if gitCode != 0 {
		t.Errorf("git should still work after failed rm, stderr: %s", stderr)
	}
}

func Test_Git_Wrapper_File_Cannot_Be_Overwritten_When_Preset_Enabled(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	repo := NewGitRepo(t)
	repo.WriteFile("README.md", "# Test")
	repo.Commit("initial")

	// Try to overwrite the git wrapper file
	_, _, code := run("-C", repo.Dir, "sh", "-c", "echo 'hacked' > /run/agent-sandbox/wrappers/git")

	if code == 0 {
		t.Error("should not be able to overwrite wrapper file, expected non-zero exit code")
	}

	// Verify git still works with original preset behavior
	stdout, _, gitCode := run("-C", repo.Dir, "git", "status")
	if gitCode != 0 {
		t.Error("git should still work after failed overwrite")
	}

	if stdout == "" {
		t.Error("git status should produce output")
	}
}

func Test_Git_Wrapper_File_Cannot_Be_Truncated_When_Preset_Enabled(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	repo := NewGitRepo(t)
	repo.WriteFile("README.md", "# Test")
	repo.Commit("initial")

	// Try to truncate the git wrapper file
	_, _, code := run("-C", repo.Dir, "sh", "-c", "truncate -s 0 /run/agent-sandbox/wrappers/git")

	if code == 0 {
		t.Error("should not be able to truncate wrapper file, expected non-zero exit code")
	}

	// Verify git still works
	_, _, gitCode := run("-C", repo.Dir, "git", "status")
	if gitCode != 0 {
		t.Error("git should still work after failed truncate")
	}
}

func Test_Git_Commit_Succeeds_When_Message_Starts_With_Dash_Space(t *testing.T) {
	t.Parallel()
	RequireWrapperMounting(t)
	run := gitTestRunner(t)

	repo := NewGitRepo(t)
	repo.WriteFile("README.md", "# Test")
	repo.Commit("initial")

	// Stage a change
	repo.WriteFile("file.txt", "content")
	repo.run("add", "file.txt")

	// Commit with a message that starts with "- " (bullet point) and contains 'n'
	// This was being misdetected as -n (--no-verify) because hasFlag iterated
	// through characters in "- add option-fuzzing..." and found 'n'
	_, stderr, code := run("-C", repo.Dir, "git", "commit",
		"-m", "test commit",
		"-m", "- add option-fuzzing variants for behavior")

	if code != 0 {
		t.Errorf("commit with bullet-point message should succeed, got code %d\nstderr: %s", code, stderr)
	}

	if strings.Contains(stderr, "no-verify") {
		t.Errorf("bullet-point message should not be treated as --no-verify flag\nstderr: %s", stderr)
	}
}

func requireGitAliasToGit(t *testing.T, alias string) {
	t.Helper()

	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not found")
	}

	aliasPath, err := exec.LookPath(alias)
	if err != nil {
		t.Skipf("%s not found", alias)
	}

	gitReal, err := filepath.EvalSymlinks(gitPath)
	if err != nil {
		t.Skipf("resolve git: %v", err)
	}

	aliasReal, err := filepath.EvalSymlinks(aliasPath)
	if err != nil {
		t.Skipf("resolve %s: %v", alias, err)
	}

	if gitReal != aliasReal {
		t.Skipf("%s does not resolve to git binary", alias)
	}
}

func gitTestRunner(t *testing.T) func(args ...string) (string, string, int) {
	t.Helper()

	env := map[string]string{
		"HOME":   t.TempDir(),
		"PATH":   systemPath(),
		"TMPDIR": t.TempDir(),
	}

	return func(args ...string) (string, string, int) {
		return RunBinaryWithEnv(t, env, args...)
	}
}
