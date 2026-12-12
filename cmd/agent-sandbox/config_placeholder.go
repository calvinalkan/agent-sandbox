package main

// This file reserves the project config path before each launch.
//
// LoadConfig reads the project config from <workdir>/.agent-sandbox.jsonc, and
// newSandbox mounts that path read-only so that sandboxed processes cannot
// change it. A read-only mount needs an existing file, though. When the path
// is missing, a sandboxed process can create it in the writable workdir, and
// the next launch in that directory loads it. Such a planted config can widen
// the sandbox, for example with an rw rule for ~/.config/gh.
//
// ExecuteSandbox therefore creates a placeholder config before it builds the
// sandbox, so the read-only mount always has a file to protect. agent-sandbox
// creates it on the host because bwrap cannot reserve a missing path: masking
// it makes bwrap create an empty file on the host that outlives the sandbox.
//
// When it creates a placeholder inside a git work tree, ExecuteSandbox also
// adds the placeholder to the repository's exclude file, so that it does not
// show up as an untracked file.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// ─── Placeholder ─────────────────────────────────────────────────────────────

// projectConfigPlaceholder is the content of a new placeholder. The comment
// tells the user why the file appeared, and {} is a config that changes nothing.
const projectConfigPlaceholder = "// agent-sandbox placeholder: stops sandboxed processes from creating a project config here. You may edit it.\n{}\n"

// createProjectConfigPlaceholder creates the project config in workDir with
// mode 0644 (subject to the umask) when nothing exists at that path, and
// reports whether it created the file. An existing file, directory or symlink
// is left untouched.
//
// When workDir is not writable, the placeholder is skipped if a sandboxed
// process could not create the config either; otherwise this is an error.
func createProjectConfigPlaceholder(workDir string, debug *DebugLogger) (bool, error) {
	path := filepath.Join(workDir, projectConfigFileName)

	// O_EXCL makes checking and creating one step, so a file that appears
	// concurrently, for example from a parallel launch, is never overwritten.
	// O_EXCL also refuses to follow a symlink at path.
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)

	switch {
	case errors.Is(err, fs.ErrExist):
		return false, nil

	case errors.Is(err, syscall.EROFS):
		// The sandbox inherits the read-only filesystem, so a sandboxed
		// process cannot create the config either.
		debug.Logf("project config placeholder: skipped, %s is on a read-only filesystem", workDir)

		return false, nil

	case errors.Is(err, syscall.EACCES):
		// A sandboxed process runs as the same user. If that user owns
		// workDir, the process can make the directory writable with chmod
		// and then create the config, so only a directory owned by someone
		// else is safe to skip.
		info, statErr := os.Stat(workDir)
		if statErr != nil {
			return false, fmt.Errorf("creating project config placeholder %s: %w", path, errors.Join(err, statErr))
		}

		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || int64(stat.Uid) == int64(os.Getuid()) {
			return false, fmt.Errorf(
				"creating project config placeholder %s: %w (you own %s, so a sandboxed process could make it writable "+
					"and create a project config there; make the directory writable or create the file yourself)",
				path, err, workDir,
			)
		}

		debug.Logf("project config placeholder: skipped, %s is not writable and owned by uid %d", workDir, stat.Uid)

		return false, nil

	case err != nil:
		return false, fmt.Errorf("creating project config placeholder %s: %w", path, err)
	}

	_, writeErr := file.WriteString(projectConfigPlaceholder)
	closeErr := file.Close()

	if writeErr != nil || closeErr != nil {
		// A partial placeholder would fail to parse on the next launch.
		removeErr := os.Remove(path)

		return false, fmt.Errorf("writing project config placeholder %s: %w", path, errors.Join(writeErr, closeErr, removeErr))
	}

	debug.Logf("project config placeholder: created %s", path)

	return true, nil
}

// ─── Git Exclude Entry ───────────────────────────────────────────────────────
//
// A new placeholder would show up in `git status` as an untracked file and
// could be committed by accident. agent-sandbox therefore adds an entry for it
// to the repository's info/exclude, the per-clone ignore file that is never
// committed. It never removes entries. A user who wants to commit a real
// project config runs `git add -f .agent-sandbox.jsonc` once; git ignores
// exclude rules for tracked files.

// projectConfigExcludeMarker precedes each entry that agent-sandbox adds, so
// that users can tell where the entry came from.
const projectConfigExcludeMarker = "# added by agent-sandbox"

// excludeProjectConfigPlaceholderFromGit adds the placeholder in workDir to
// the info/exclude file of the git work tree that contains workDir. It does
// nothing when workDir is not in a work tree that git can use, when git is
// not installed, when the placeholder is tracked, or when the entry exists.
//
// The returned error means that the entry could not be added. The placeholder
// protects the config path regardless, so callers report the error as a
// warning.
func excludeProjectConfigPlaceholderFromGit(ctx context.Context, workDir string, env map[string]string, debug *DebugLogger) error {
	// agent-sandbox runs git outside the sandbox, in a repository that
	// sandboxed processes may have been able to configure, for example when
	// the @git preset is disabled. Reading the index runs the command named by
	// core.fsmonitor, so every git call disables it. git runs with the user's
	// environment, so that it finds the same repository as their own git
	// commands.
	runGit := func(args ...string) (string, error) {
		var stdout, stderr bytes.Buffer

		gitArgs := []string{"-c", "core.fsmonitor=false"}
		gitArgs = append(gitArgs, args...)

		cmd := exec.CommandContext(ctx, "git", gitArgs...)
		cmd.Dir = workDir
		cmd.Env = envMapToSlice(env)
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr

		err := cmd.Run()
		if err != nil {
			return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
		}

		return stdout.String(), nil
	}

	// ── Locate The Exclude File ──

	// Git reports where info/exclude lives. In a linked worktree it lives in
	// the shared common git directory, not in the worktree's own git
	// directory. The prefix is workDir's path relative to the work tree's top
	// level, such as "sub/dir/", and is empty at the top level.
	revParse, err := runGit("rev-parse", "--is-inside-work-tree", "--show-prefix", "--git-path", "info/exclude")
	if errors.Is(err, exec.ErrNotFound) {
		debug.Logf("git exclude: skipped, git is not installed")

		return nil
	}

	if err != nil {
		// Git fails outside a repository and in a repository it refuses to use,
		// for example one owned by another user. `git status` fails there as
		// well, so the placeholder cannot show up in it.
		debug.Logf("git exclude: skipped, %s is not in a usable git repository: %v", workDir, err)

		return nil
	}

	revParseLines := strings.Split(strings.TrimSuffix(revParse, "\n"), "\n")
	if len(revParseLines) != 3 {
		return fmt.Errorf("unexpected output from git rev-parse in %s: %q", workDir, revParse)
	}

	if revParseLines[0] != "true" {
		// workDir is inside a git directory, such as .git, not a work tree.
		debug.Logf("git exclude: skipped, %s is not in a git work tree", workDir)

		return nil
	}

	workTreePrefix := revParseLines[1]

	excludePath := revParseLines[2]
	if !filepath.IsAbs(excludePath) {
		excludePath = filepath.Join(workDir, excludePath)
	}

	// ── Skip Tracked Placeholders ──

	// A tracked file can be missing from the work tree, for example after the
	// user deleted it. Exclude rules do not apply to tracked files, so an
	// entry would only add noise.
	tracked, err := runGit("ls-files", "-z", "--", projectConfigFileName)
	if err != nil {
		return err
	}

	if tracked != "" {
		debug.Logf("git exclude: skipped, %s is tracked", projectConfigFileName)

		return nil
	}

	// ── Append The Entry ──

	// The leading slash anchors the pattern to this one path, so that it
	// does not also hide project configs in other directories.
	entry := "/" + escapeGitignorePattern(workTreePrefix) + projectConfigFileName

	exclude, err := os.ReadFile(excludePath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("reading %s: %w", excludePath, err)
	}

	excludeLines := strings.Split(strings.ReplaceAll(string(exclude), "\r\n", "\n"), "\n")
	if slices.Contains(excludeLines, entry) {
		debug.Logf("git exclude: %s already has %s", excludePath, entry)

		return nil
	}

	addition := projectConfigExcludeMarker + "\n" + entry + "\n"
	if len(exclude) > 0 && !bytes.HasSuffix(exclude, []byte("\n")) {
		addition = "\n" + addition
	}

	// Git creates info/ in new repositories, but a repository initialized
	// from a custom template can lack it.
	err = os.MkdirAll(filepath.Dir(excludePath), 0o750)
	if err != nil {
		return fmt.Errorf("creating %s: %w", filepath.Dir(excludePath), err)
	}

	file, err := os.OpenFile(excludePath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("opening %s: %w", excludePath, err)
	}

	_, writeErr := file.WriteString(addition)
	closeErr := file.Close()

	if writeErr != nil || closeErr != nil {
		return fmt.Errorf("writing %s: %w", excludePath, errors.Join(writeErr, closeErr))
	}

	debug.Logf("git exclude: added %s to %s", entry, excludePath)

	return nil
}

// escapeGitignorePattern escapes the characters that gitignore patterns treat
// as wildcards or escapes, so that a path matches only itself.
func escapeGitignorePattern(path string) string {
	var escaped strings.Builder

	for _, r := range path {
		if strings.ContainsRune(`\*?[`, r) {
			escaped.WriteByte('\\')
		}

		escaped.WriteRune(r)
	}

	return escaped.String()
}
