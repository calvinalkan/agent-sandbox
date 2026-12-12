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

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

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
