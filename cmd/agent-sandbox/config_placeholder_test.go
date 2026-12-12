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
