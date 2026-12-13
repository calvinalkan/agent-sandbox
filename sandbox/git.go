//go:build linux

package sandbox

// This file contains git-specific preset helpers.
//
// The @git and @git-strict presets protect repository metadata from modification.
// The strict variant additionally makes non-current branch refs read-only while
// allowing updates to the current branch (so typical git workflows still work).
import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// gitPresetRules returns policy mounts that protect git metadata.
//
// When strict is false, it protects hooks and config.
// When strict is true, it additionally protects refs/heads (except the current
// branch ref, which remains writable when not in detached HEAD).
func gitPresetRules(workDir string, strict bool) ([]Mount, error) {
	dirs, err := discoverGitDirs(workDir)
	if err != nil {
		return nil, err
	}

	dotGit, gitDir, commonGitDir := dirs.dotGit, dirs.gitDir, dirs.commonGitDir

	if gitDir == "" {
		return nil, nil
	}

	// Besides hooks and config, protect the pointers that decide which hooks
	// and config git uses: commondir and gitdir in gitDir, which exist in
	// linked worktrees, and the .git file of a linked worktree or submodule.
	// A sandboxed process that rewrites one of them can send the user's next
	// git command to a directory with its own hooks and config.
	mounts := []Mount{
		ROTry(filepath.Join(gitDir, "hooks")),
		ROTry(filepath.Join(gitDir, "config")),
		ROTry(filepath.Join(gitDir, "commondir")),
		ROTry(filepath.Join(gitDir, "gitdir")),
	}

	if dotGit != gitDir {
		mounts = append(mounts, ROTry(dotGit))
	}

	if commonGitDir != "" {
		// When in a linked worktree, the worktree's git directory (gitDir) and
		// shared repository state (objects, refs/heads, logs/refs/heads) live
		// inside the common git directory (either a main repo's .git or a bare
		// repository). Since @base may keep the common directory read-only,
		// explicitly grant RW access to gitDir and those shared subdirectories
		// so staging and committing work, while keeping hooks, config, sibling
		// worktrees, and any main working tree read-only.
		mounts = append(mounts,
			RW(gitDir),
			RWTry(filepath.Join(commonGitDir, "objects")),
			RWTry(filepath.Join(commonGitDir, "refs", "heads")),
			RWTry(filepath.Join(commonGitDir, "logs", "refs", "heads")),
			ROTry(filepath.Join(commonGitDir, "hooks")),
			ROTry(filepath.Join(commonGitDir, "config")),
		)
	}

	if !strict {
		return mounts, nil
	}

	headRef, detached, err := gitHeadState(gitDir)
	if err != nil {
		return nil, err
	}

	refsRoot := gitDir
	if commonGitDir != "" {
		refsRoot = commonGitDir
	}

	headsDir := filepath.Join(refsRoot, "refs", "heads")

	headInfo, err := os.Stat(headsDir)
	if err != nil {
		return nil, fmt.Errorf("git heads dir %q: %w", headsDir, err)
	}

	if !headInfo.IsDir() {
		return nil, fmt.Errorf("git heads dir %q is not a directory", headsDir)
	}

	// Git commit needs to create lock files (e.g. refs/heads/master.lock) in the
	// refs/heads directory. If we mount the directory as RO, new files cannot be
	// created even if existing files are remounted RW.
	//
	// Instead, we iterate over all branch refs and mount each non-current branch
	// as RO, leaving the directory itself writable so the current branch can be
	// updated via the lock-file mechanism.
	branchRefs, err := collectBranchRefs(headsDir)
	if err != nil {
		return nil, err
	}

	currentRefPath := ""
	if !detached {
		currentRefPath = filepath.Join(headsDir, filepath.FromSlash(headRef))
	}

	for _, refPath := range branchRefs {
		if refPath == currentRefPath {
			continue
		}

		mounts = append(mounts, RO(refPath))
	}

	mounts = append(mounts, RO(filepath.Join(refsRoot, "refs", "tags")))

	packedRefsPath := filepath.Join(refsRoot, "packed-refs")

	packedInfo, err := os.Stat(packedRefsPath)
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, fmt.Errorf("stat packed refs %q: %w", packedRefsPath, err)
		}
	} else {
		if packedInfo.IsDir() {
			return nil, fmt.Errorf("packed refs %q is a directory", packedRefsPath)
		}

		mounts = append(mounts, RO(packedRefsPath))
	}

	return mounts, nil
}

// gitDirs locates the git metadata of a work tree.
type gitDirs struct {
	// dotGit is the .git entry in the work tree: the git directory itself, or
	// a file that points to it.
	dotGit       string
	gitDir       string
	commonGitDir string
}

// discoverGitDirs discovers the effective git directory for workDir by walking
// upward from workDir until a .git directory or file is found.
//
// It supports normal repositories (a .git directory), linked worktrees of normal
// repositories, and linked worktrees of bare repositories (via <gitdir>/commondir).
//
// When workDir is inside a linked worktree, commonGitDir is returned alongside
// gitDir so shared metadata and hooks/config can be mounted appropriately.
func discoverGitDirs(workDir string) (gitDirs, error) {
	dir := filepath.Clean(workDir)

	var (
		repoRoot string
		gitPath  string
		info     os.FileInfo
	)

	for {
		candidate := filepath.Join(dir, ".git")

		statInfo, err := os.Lstat(candidate)
		if err == nil {
			repoRoot = dir
			gitPath = candidate
			info = statInfo

			break
		}

		if !os.IsNotExist(err) {
			return gitDirs{}, fmt.Errorf("stat git path %q: %w", candidate, err)
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			return gitDirs{}, nil
		}

		dir = parent
	}

	if info.IsDir() {
		return gitDirs{dotGit: gitPath, gitDir: gitPath}, nil
	}

	// Worktrees commonly use a .git file containing "gitdir: <path>".
	data, err := os.ReadFile(gitPath)
	if err != nil {
		return gitDirs{}, fmt.Errorf("read git file %q: %w", gitPath, err)
	}

	line := strings.TrimSpace(string(data))
	if line == "" {
		return gitDirs{}, fmt.Errorf("git file %q is empty", gitPath)
	}

	const prefix = "gitdir:"

	if !strings.HasPrefix(strings.ToLower(line), prefix) {
		return gitDirs{}, fmt.Errorf("git file %q does not start with %q", gitPath, prefix)
	}

	gitDirPath := strings.TrimSpace(line[len(prefix):])

	if gitDirPath == "" {
		return gitDirs{}, fmt.Errorf("git file %q has empty gitdir path", gitPath)
	}

	if !filepath.IsAbs(gitDirPath) {
		gitDirPath = filepath.Join(repoRoot, gitDirPath)
	}

	gitDirPath = filepath.Clean(gitDirPath)
	if !filepath.IsAbs(gitDirPath) {
		return gitDirs{}, fmt.Errorf("gitdir path %q from %q is not absolute", gitDirPath, gitPath)
	}

	info, err = os.Stat(gitDirPath)
	if err != nil {
		return gitDirs{}, fmt.Errorf("gitdir %q not found: %w", gitDirPath, err)
	}

	if !info.IsDir() {
		return gitDirs{}, fmt.Errorf("gitdir %q is not a directory", gitDirPath)
	}

	commonGitDir, err := resolveCommonGitDir(gitDirPath)
	if err != nil {
		return gitDirs{}, err
	}

	return gitDirs{dotGit: gitPath, gitDir: gitDirPath, commonGitDir: commonGitDir}, nil
}

// resolveCommonGitDir locates the shared common git directory for a linked
// worktree gitdir. It prefers Git's standard <gitdir>/commondir file (which
// works for both normal and bare repositories) and falls back to the
// "/.git/worktrees/" layout for minimal test fixtures without commondir.
func resolveCommonGitDir(gitDirPath string) (string, error) {
	commonDirFile := filepath.Join(gitDirPath, "commondir")

	data, err := os.ReadFile(commonDirFile)
	if err == nil {
		raw := strings.TrimSpace(string(data))
		if raw == "" {
			return "", fmt.Errorf("git commondir file %q is empty", commonDirFile)
		}

		common := raw
		if !filepath.IsAbs(common) {
			common = filepath.Join(gitDirPath, common)
		}

		common = filepath.Clean(common)

		info, statErr := os.Stat(common)
		if statErr != nil {
			return "", fmt.Errorf("git commondir %q not found: %w", common, statErr)
		}

		if !info.IsDir() {
			return "", fmt.Errorf("git commondir %q is not a directory", common)
		}

		if common == gitDirPath {
			return "", nil
		}

		return common, nil
	}

	if !os.IsNotExist(err) {
		return "", fmt.Errorf("read git commondir %q: %w", commonDirFile, err)
	}

	const worktreesMarker = "/.git/worktrees/"

	if idx := strings.Index(gitDirPath, worktreesMarker); idx > 0 {
		return filepath.Join(gitDirPath[:idx], ".git"), nil
	}

	return "", nil
}

// gitHeadState reads .git/HEAD and determines whether the repo is detached.
//
// For non-detached HEAD, it returns the branch name under refs/heads/.
func gitHeadState(gitDir string) (string, bool, error) {
	headPath := filepath.Join(gitDir, "HEAD")

	head, err := os.ReadFile(headPath)
	if err != nil {
		return "", false, fmt.Errorf("read git HEAD %q: %w", headPath, err)
	}

	line := strings.TrimSpace(string(head))
	if line == "" {
		return "", false, fmt.Errorf("git HEAD %q is empty", headPath)
	}

	const refPrefix = "ref: "
	if strings.HasPrefix(line, refPrefix) {
		ref := strings.TrimSpace(line[len(refPrefix):])
		if ref == "" {
			return "", false, fmt.Errorf("git HEAD %q has empty ref", headPath)
		}

		const headsPrefix = "refs/heads/"
		if after, ok := strings.CutPrefix(ref, headsPrefix); ok {
			if after == "" {
				return "", false, fmt.Errorf("git HEAD %q points to an empty branch", headPath)
			}

			return after, false, nil
		}

		return "", false, fmt.Errorf("git HEAD %q references unsupported ref %q", headPath, ref)
	}

	return "", true, nil
}

// collectBranchRefs walks the refs/heads directory and returns all ref file paths.
// Git branch refs can be nested (e.g., refs/heads/feature/foo), so we walk recursively.
func collectBranchRefs(headsDir string) ([]string, error) {
	var refs []string

	err := filepath.WalkDir(headsDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if d.IsDir() {
			return nil
		}

		refs = append(refs, path)

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk refs/heads %q: %w", headsDir, err)
	}

	return refs, nil
}
