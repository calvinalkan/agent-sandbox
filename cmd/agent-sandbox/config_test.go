package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
)

// =============================================================================
// Defaults
// =============================================================================

func Test_LoadConfig_Returns_Defaults_When_No_Config_Files_Exist(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		want: Config{
			Network:  boolPtr(true),
			Docker:   boolPtr(false),
			Commands: defaultCommands(),
		},
	}).run(t)
}

// =============================================================================
// Project Config Loading
// =============================================================================

func Test_LoadConfig_Loads_Project_Jsonc_File(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		files: map[string]string{
			".agent-sandbox.jsonc": `{
				// this is a comment
				"network": false
			}`,
		},
		want: Config{
			Network:  boolPtr(false),
			Docker:   boolPtr(false),
			Commands: defaultCommands(),
		},
	}).run(t)
}

func Test_LoadConfig_Allows_Comments_When_Project_Config_Has_Line_And_Block_Comments(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		files: map[string]string{
			".agent-sandbox.jsonc": `{
				// line comment
				/* block comment */
				"docker": true
			}`,
		},
		want: Config{
			Network:  boolPtr(true),
			Docker:   boolPtr(true),
			Commands: defaultCommands(),
		},
	}).run(t)
}

// =============================================================================
// Global Config Loading
// =============================================================================

func Test_LoadConfig_Loads_Global_Jsonc_File(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		globalFiles: map[string]string{
			"agent-sandbox/config.jsonc": `{
				// global comment
				"docker": true
			}`,
		},
		want: Config{
			Network:  boolPtr(true),
			Docker:   boolPtr(true),
			Commands: defaultCommands(),
		},
	}).run(t)
}

// =============================================================================
// Config Layering
// =============================================================================

func Test_LoadConfig_Project_Overrides_Global(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		globalFiles: map[string]string{
			"agent-sandbox/config.jsonc": `{"network": false, "docker": true}`,
		},
		files: map[string]string{
			".agent-sandbox.jsonc": `{"network": true}`,
		},
		want: Config{
			Network:  boolPtr(true), // project overrides
			Docker:   boolPtr(true), // kept from global
			Commands: defaultCommands(),
		},
	}).run(t)
}

func Test_LoadConfig_Explicit_Config_Replaces_Project_But_Not_Global(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		globalFiles: map[string]string{
			"agent-sandbox/config.jsonc": `{"docker": true}`,
		},
		files: map[string]string{
			"custom.json":          `{"network": false}`,
			".agent-sandbox.jsonc": `{"network": true, "docker": false}`,
		},
		configPath: "custom.json",
		want: Config{
			Network:  boolPtr(false), // from custom.json
			Docker:   boolPtr(true),  // from global (project skipped)
			Commands: defaultCommands(),
		},
	}).run(t)
}

func Test_LoadConfig_Loads_Systemd_Scope_Properties_When_Project_Config_Sets_Limits(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		files: map[string]string{
			".agent-sandbox.jsonc": `{
				"limits": {
					"memory": "12G",
					"swap": "1G",
					"tasks": 256,
					"cpu": "300%"
				}
			}`,
		},
		want: Config{
			Network:  boolPtr(true),
			Docker:   boolPtr(false),
			Limits:   systemdScopeLimitsConfig{Memory: "12G", Swap: "1G", Tasks: 256, CPU: "300%"},
			Commands: defaultCommands(),
		},
	}).run(t)
}

func Test_LoadConfig_Merges_Systemd_Scope_Properties_When_Project_Overrides_Global_Limits(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		globalFiles: map[string]string{
			"agent-sandbox/config.jsonc": `{
				"limits": {
					"memory": "12G",
					"swap": "1G",
					"tasks": 256,
					"cpu": "300%"
				}
			}`,
		},
		files: map[string]string{
			".agent-sandbox.jsonc": `{
				"limits": {
					"memory": "8G",
					"swap": "0"
				}
			}`,
		},
		want: Config{
			Network:  boolPtr(true),
			Docker:   boolPtr(false),
			Limits:   systemdScopeLimitsConfig{Memory: "8G", Swap: "0", Tasks: 256, CPU: "300%"},
			Commands: defaultCommands(),
		},
	}).run(t)
}

// =============================================================================
// Filesystem Arrays
// =============================================================================

func Test_LoadConfig_Sets_All_Filesystem_Fields_From_Project(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		files: map[string]string{
			".agent-sandbox.jsonc": `{
				"filesystem": {
					"presets": ["!@lint/python"],
					"ro": ["/project/ro"],
					"rw": ["/project/rw"],
					"exclude": ["/project/exclude"]
				}
			}`,
		},
		want: Config{
			Network: boolPtr(true),
			Docker:  boolPtr(false),
			Filesystem: FilesystemConfig{
				Presets: []string{"!@lint/python"},
				Ro:      []string{"/project/ro"},
				Rw:      []string{"/project/rw"},
				Exclude: []string{"/project/exclude"},
			},
			Commands: defaultCommands(),
		},
	}).run(t)
}

func Test_LoadConfig_Concatenates_Global_And_Project_Filesystem_Arrays(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		globalFiles: map[string]string{
			"agent-sandbox/config.jsonc": `{
				"filesystem": {
					"presets": ["!@lint/go"],
					"ro": ["/global/ro"],
					"rw": ["/global/rw"],
					"exclude": ["/global/exclude"]
				}
			}`,
		},
		files: map[string]string{
			".agent-sandbox.jsonc": `{
				"filesystem": {
					"presets": ["!@lint/python"],
					"ro": ["/project/ro"],
					"rw": ["/project/rw"],
					"exclude": ["/project/exclude"]
				}
			}`,
		},
		want: Config{
			Network: boolPtr(true),
			Docker:  boolPtr(false),
			Filesystem: FilesystemConfig{
				Presets: []string{"!@lint/go", "!@lint/python"},
				Ro:      []string{"/global/ro", "/project/ro"},
				Rw:      []string{"/global/rw", "/project/rw"},
				Exclude: []string{"/global/exclude", "/project/exclude"},
			},
			Commands: defaultCommands(),
		},
	}).run(t)
}

func Test_LoadConfig_Preserves_Global_Filesystem_When_Project_Is_Empty(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		globalFiles: map[string]string{
			"agent-sandbox/config.jsonc": `{
				"filesystem": {
					"ro": ["/global/ro"],
					"rw": ["/global/rw"]
				}
			}`,
		},
		files: map[string]string{
			".agent-sandbox.jsonc": `{"network": false}`,
		},
		want: Config{
			Network: boolPtr(false),
			Docker:  boolPtr(false),
			Filesystem: FilesystemConfig{
				Ro: []string{"/global/ro"},
				Rw: []string{"/global/rw"},
			},
			Commands: defaultCommands(),
		},
	}).run(t)
}

// =============================================================================
// Devices
// =============================================================================

func Test_LoadConfig_Concatenates_Devices_When_Global_And_Project_Set_Them(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		globalFiles: map[string]string{
			"agent-sandbox/config.jsonc": `{"filesystem": {"devices": ["/dev/null"]}}`,
		},
		files: map[string]string{
			".agent-sandbox.jsonc": `{"filesystem": {"devices": ["/dev/zero"]}}`,
		},
		want: Config{
			Network:    boolPtr(true),
			Docker:     boolPtr(false),
			Filesystem: FilesystemConfig{Devices: []string{"/dev/null", "/dev/zero"}},
			Commands:   defaultCommands(),
		},
	}).run(t)
}

func Test_LoadConfig_Accepts_Device_When_Path_Is_Missing(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		files: map[string]string{
			".agent-sandbox.jsonc": `{"filesystem": {"devices": ["/dev/agent-sandbox-missing"]}}`,
		},
		want: Config{
			Network:    boolPtr(true),
			Docker:     boolPtr(false),
			Filesystem: FilesystemConfig{Devices: []string{"/dev/agent-sandbox-missing"}},
			Commands:   defaultCommands(),
		},
	}).run(t)
}

func Test_LoadConfig_Returns_Error_When_Device_Is_Relative(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		files: map[string]string{
			".agent-sandbox.jsonc": `{"filesystem": {"devices": ["dev/kvm"]}}`,
		},
		wantErr: "must be an absolute path under /dev/",
	}).run(t)
}

func Test_LoadConfig_Returns_Error_When_Device_Is_Outside_Dev(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		files: map[string]string{
			".agent-sandbox.jsonc": `{"filesystem": {"devices": ["/dev/../tmp"]}}`,
		},
		wantErr: "must be an absolute path under /dev/",
	}).run(t)
}

func Test_LoadConfig_Returns_Error_When_Device_Is_A_Directory(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		files: map[string]string{
			".agent-sandbox.jsonc": `{"filesystem": {"devices": ["/dev/pts"]}}`,
		},
		wantErr: "not a device node",
	}).run(t)
}

// =============================================================================
// Commands
// =============================================================================

func Test_LoadConfig_Parses_All_Command_Rule_Types(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		files: map[string]string{
			".agent-sandbox.jsonc": `{
				"commands": {
					"git": "@git",
					"rm": false,
					"npm": true,
					"curl": "~/bin/curl-wrapper"
				}
			}`,
		},
		want: Config{
			Network: boolPtr(true),
			Docker:  boolPtr(false),
			Commands: map[string]CommandRule{
				"git":  {Kind: CommandRulePreset, Value: "@git"},
				"rm":   {Kind: CommandRuleBlock},
				"npm":  {Kind: CommandRuleExplicitAllow},
				"curl": {Kind: CommandRuleScript, Value: "~/bin/curl-wrapper"},
			},
		},
	}).run(t)
}

func Test_LoadConfig_Project_Commands_Override_Global_Commands(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		globalFiles: map[string]string{
			"agent-sandbox/config.jsonc": `{
				"commands": {
					"git": "@git",
					"rm": false
				}
			}`,
		},
		files: map[string]string{
			".agent-sandbox.jsonc": `{
				"commands": {
					"git": true
				}
			}`,
		},
		want: Config{
			Network: boolPtr(true),
			Docker:  boolPtr(false),
			Commands: map[string]CommandRule{
				"git": {Kind: CommandRuleExplicitAllow}, // project overrides
				"rm":  {Kind: CommandRuleBlock},         // kept from global
			},
		},
	}).run(t)
}

func Test_LoadConfig_Project_Commands_Add_To_Defaults(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		files: map[string]string{
			".agent-sandbox.jsonc": `{
				"commands": {
					"rm": false
				}
			}`,
		},
		want: Config{
			Network: boolPtr(true),
			Docker:  boolPtr(false),
			Commands: map[string]CommandRule{
				"git": {Kind: CommandRulePreset, Value: "@git"}, // default preserved
				"rm":  {Kind: CommandRuleBlock},                 // added by project
			},
		},
	}).run(t)
}

func Test_LoadConfig_Commands_Three_Layer_Override(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		globalFiles: map[string]string{
			"agent-sandbox/config.jsonc": `{
				"commands": {
					"git": false,
					"npm": "~/npm-wrapper"
				}
			}`,
		},
		files: map[string]string{
			".agent-sandbox.jsonc": `{
				"commands": {
					"npm": true
				}
			}`,
		},
		want: Config{
			Network: boolPtr(true),
			Docker:  boolPtr(false),
			Commands: map[string]CommandRule{
				"git": {Kind: CommandRuleBlock},         // global overrode default
				"npm": {Kind: CommandRuleExplicitAllow}, // project overrode global
			},
		},
	}).run(t)
}

func Test_LoadConfig_Preserves_Default_Commands_When_Commands_Section_Empty(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		files: map[string]string{
			".agent-sandbox.jsonc": `{
				"network": false,
				"commands": {}
			}`,
		},
		want: Config{
			Network:  boolPtr(false),
			Docker:   boolPtr(false),
			Commands: defaultCommands(),
		},
	}).run(t)
}

// =============================================================================
// Errors
// =============================================================================

func Test_LoadConfig_Returns_Rename_Hint_When_Legacy_Project_Json_Exists(t *testing.T) {
	t.Parallel()

	workDir := t.TempDir()
	legacyPath := filepath.Join(workDir, ".agent-sandbox.json")
	mustWriteFile(t, legacyPath, `{"filesystem": {"exclude": ["~/.config/gh"]}}`)

	_, err := LoadConfig(LoadConfigInput{
		WorkDirOverride: workDir,
		EnvVars:         map[string]string{"XDG_CONFIG_HOME": t.TempDir()},
	})

	want := legacyPath + ": .json config files are no longer read; check its contents, then rename it to " +
		filepath.Join(workDir, ".agent-sandbox.jsonc")
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
}

func Test_LoadConfig_Returns_Rename_Hint_When_Legacy_Global_Json_Exists(t *testing.T) {
	t.Parallel()

	xdgConfigHome := t.TempDir()
	legacyPath := filepath.Join(xdgConfigHome, "agent-sandbox", "config.json")
	mustMkdir(t, filepath.Dir(legacyPath))
	mustWriteFile(t, legacyPath, `{"filesystem": {"exclude": ["~/.config/gh"]}}`)

	_, err := LoadConfig(LoadConfigInput{
		WorkDirOverride: t.TempDir(),
		EnvVars:         map[string]string{"XDG_CONFIG_HOME": xdgConfigHome},
	})

	want := legacyPath + ": .json config files are no longer read; check its contents, then rename it to " +
		filepath.Join(xdgConfigHome, "agent-sandbox", "config.jsonc")
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
}

func Test_LoadConfig_Returns_Rename_Hint_When_Legacy_Project_Json_Exists_Next_To_Jsonc(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		files: map[string]string{
			".agent-sandbox.json":  `{}`,
			".agent-sandbox.jsonc": `{}`,
		},
		wantErr: ".agent-sandbox.json: .json config files are no longer read",
	}).run(t)
}

func Test_LoadConfig_Returns_Rename_Hint_When_Legacy_Global_Json_Exists_With_Explicit_Config(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		globalFiles: map[string]string{
			"agent-sandbox/config.json": `{}`,
		},
		files: map[string]string{
			"custom.jsonc": `{}`,
		},
		configPath: "custom.jsonc",
		wantErr:    "config.json: .json config files are no longer read",
	}).run(t)
}

func Test_LoadConfig_Ignores_Legacy_Project_Json_When_Explicit_Config_Replaces_Project_Config(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		files: map[string]string{
			".agent-sandbox.json": `{"network": true}`,
			"custom.json":         `{"network": false}`,
		},
		configPath: "custom.json",
		want: Config{
			Network:  boolPtr(false),
			Docker:   boolPtr(false),
			Commands: defaultCommands(),
		},
	}).run(t)
}

func Test_LoadConfig_Returns_Error_When_Project_Config_Is_A_Directory(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		files: map[string]string{
			".agent-sandbox.jsonc/file": `{}`,
		},
		wantErr: "is a directory",
	}).run(t)
}

func Test_LoadConfig_Returns_Error_When_Explicit_Config_Not_Found(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		configPath: "nonexistent.json",
		wantErr:    "no such file",
	}).run(t)
}

func Test_LoadConfig_Returns_Error_When_Project_Json_Invalid(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		files: map[string]string{
			".agent-sandbox.jsonc": `{invalid}`,
		},
		wantErr: "parsing config",
	}).run(t)
}

func Test_LoadConfig_Returns_Error_When_Global_Json_Invalid(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		globalFiles: map[string]string{
			"agent-sandbox/config.jsonc": `{not valid json}`,
		},
		wantErr: "parsing config",
	}).run(t)
}

func Test_LoadConfig_Returns_Error_When_Command_Rule_Is_Number(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		files: map[string]string{
			".agent-sandbox.jsonc": `{"commands": {"git": 123}}`,
		},
		wantErr: "must be boolean or string",
	}).run(t)
}

func Test_LoadConfig_Returns_Error_When_Command_Rule_Is_Array(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		files: map[string]string{
			".agent-sandbox.jsonc": `{"commands": {"git": []}}`,
		},
		wantErr: "must be boolean or string",
	}).run(t)
}

func Test_LoadConfig_Returns_Error_When_Command_Rule_Is_Object(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		files: map[string]string{
			".agent-sandbox.jsonc": `{"commands": {"git": {}}}`,
		},
		wantErr: "must be boolean or string",
	}).run(t)
}

func Test_LoadConfig_Returns_Error_When_Command_Rule_Is_Null(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		files: map[string]string{
			".agent-sandbox.jsonc": `{"commands": {"git": null}}`,
		},
		wantErr: "must be boolean or string",
	}).run(t)
}

func Test_LoadConfig_Error_Message_Includes_File_Path(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		files: map[string]string{
			".agent-sandbox.jsonc": `{invalid}`,
		},
		wantErr: ".agent-sandbox.jsonc",
	}).run(t)
}

func Test_LoadConfig_Returns_Error_When_Top_Level_Field_Is_Unknown(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		files: map[string]string{
			".agent-sandbox.jsonc": `{"readonly": ["Makefile"]}`,
		},
		wantErr: `unknown field "readonly"`,
	}).run(t)
}

func Test_LoadConfig_Returns_Error_When_Global_Config_Has_Unknown_Field(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		globalFiles: map[string]string{
			"agent-sandbox/config.jsonc": `{"unknown_option": true}`,
		},
		wantErr: `unknown field "unknown_option"`,
	}).run(t)
}

func Test_LoadConfig_Returns_Error_When_Filesystem_Has_Unknown_Nested_Field(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		files: map[string]string{
			".agent-sandbox.jsonc": `{"filesystem": {"readonly": ["Makefile"]}}`,
		},
		wantErr: `unknown field "readonly"`,
	}).run(t)
}

func Test_LoadConfig_Returns_Error_When_Field_Name_Is_Misspelled(t *testing.T) {
	t.Parallel()

	(&configTestCase{
		files: map[string]string{
			".agent-sandbox.jsonc": `{"netwerk": true}`,
		},
		wantErr: `unknown field "netwerk"`,
	}).run(t)
}

// =============================================================================
// Metadata Tracking (path-dependent, tested separately)
// =============================================================================

func Test_LoadConfig_Tracks_Global_Config_Path(t *testing.T) {
	t.Parallel()

	workDir := t.TempDir()
	xdgConfigHome := t.TempDir()

	globalPath := filepath.Join(xdgConfigHome, "agent-sandbox", "config.jsonc")
	mustMkdir(t, filepath.Dir(globalPath))
	mustWriteFile(t, globalPath, `{}`)

	got, err := LoadConfig(LoadConfigInput{
		WorkDirOverride: workDir,
		EnvVars:         map[string]string{"XDG_CONFIG_HOME": xdgConfigHome},
	})
	if err != nil {
		t.Fatal(err)
	}

	if got.LoadedConfigFiles["global"] != globalPath {
		t.Errorf("LoadedConfigFiles[global] = %q, want %q", got.LoadedConfigFiles["global"], globalPath)
	}
}

func Test_LoadConfig_Tracks_Project_Config_Path(t *testing.T) {
	t.Parallel()

	workDir := t.TempDir()
	xdgConfigHome := t.TempDir()

	projectPath := filepath.Join(workDir, ".agent-sandbox.jsonc")
	mustWriteFile(t, projectPath, `{}`)

	got, err := LoadConfig(LoadConfigInput{
		WorkDirOverride: workDir,
		EnvVars:         map[string]string{"XDG_CONFIG_HOME": xdgConfigHome},
	})
	if err != nil {
		t.Fatal(err)
	}

	if got.LoadedConfigFiles["project"] != projectPath {
		t.Errorf("LoadedConfigFiles[project] = %q, want %q", got.LoadedConfigFiles["project"], projectPath)
	}
}

func Test_LoadConfig_Tracks_Explicit_Config_And_Skips_Project(t *testing.T) {
	t.Parallel()

	workDir := t.TempDir()
	xdgConfigHome := t.TempDir()

	explicitPath := filepath.Join(workDir, "custom.json")
	mustWriteFile(t, explicitPath, `{}`)
	mustWriteFile(t, filepath.Join(workDir, ".agent-sandbox.jsonc"), `{}`)

	got, err := LoadConfig(LoadConfigInput{
		WorkDirOverride: workDir,
		ConfigPath:      "custom.json",
		EnvVars:         map[string]string{"XDG_CONFIG_HOME": xdgConfigHome},
	})
	if err != nil {
		t.Fatal(err)
	}

	if got.LoadedConfigFiles["explicit"] != explicitPath {
		t.Errorf("LoadedConfigFiles[explicit] = %q, want %q", got.LoadedConfigFiles["explicit"], explicitPath)
	}

	if _, ok := got.LoadedConfigFiles["project"]; ok {
		t.Error("LoadedConfigFiles[project] should not be set when using --config")
	}
}

func Test_LoadConfig_Tracks_Global_And_Project_Filesystem_Separately(t *testing.T) {
	t.Parallel()

	workDir := t.TempDir()
	xdgConfigHome := t.TempDir()

	globalPath := filepath.Join(xdgConfigHome, "agent-sandbox", "config.jsonc")
	mustMkdir(t, filepath.Dir(globalPath))
	mustWriteFile(t, globalPath, `{"filesystem":{"ro":["/global/path"]}}`)
	mustWriteFile(t, filepath.Join(workDir, ".agent-sandbox.jsonc"), `{"filesystem":{"ro":["/project/path"]}}`)

	got, err := LoadConfig(LoadConfigInput{
		WorkDirOverride: workDir,
		EnvVars:         map[string]string{"XDG_CONFIG_HOME": xdgConfigHome},
	})
	if err != nil {
		t.Fatal(err)
	}

	wantGlobal := FilesystemConfig{Ro: []string{"/global/path"}}
	wantProject := FilesystemConfig{Ro: []string{"/project/path"}}
	wantMerged := FilesystemConfig{Ro: []string{"/global/path", "/project/path"}}

	if diff := cmp.Diff(wantGlobal, got.GlobalFilesystem); diff != "" {
		t.Errorf("GlobalFilesystem mismatch (-want +got):\n%s", diff)
	}

	if diff := cmp.Diff(wantProject, got.ProjectFilesystem); diff != "" {
		t.Errorf("ProjectFilesystem mismatch (-want +got):\n%s", diff)
	}

	if diff := cmp.Diff(wantMerged, got.Filesystem); diff != "" {
		t.Errorf("Filesystem (merged) mismatch (-want +got):\n%s", diff)
	}
}

// =============================================================================
// Test Helpers
// =============================================================================

// cmpConfig compares Config structs, ignoring fields that vary per test (paths, etc.)
var cmpConfig = cmp.Options{
	cmpopts.IgnoreFields(Config{}, "EffectiveCwd", "LoadedConfigFiles", "GlobalFilesystem", "ProjectFilesystem"),
}

// configTestCase defines a single LoadConfig test.
type configTestCase struct {
	files       map[string]string // relative to workDir
	globalFiles map[string]string // relative to XDG_CONFIG_HOME
	configPath  string            // --config flag
	want        Config
	wantErr     string
}

// run executes the test case.
func (tc *configTestCase) run(t *testing.T) {
	t.Helper()

	workDir := t.TempDir()
	xdgConfigHome := t.TempDir()

	for path, content := range tc.files {
		fullPath := filepath.Join(workDir, path)
		mustMkdir(t, filepath.Dir(fullPath))
		mustWriteFile(t, fullPath, content)
	}

	for path, content := range tc.globalFiles {
		fullPath := filepath.Join(xdgConfigHome, path)
		mustMkdir(t, filepath.Dir(fullPath))
		mustWriteFile(t, fullPath, content)
	}

	got, err := LoadConfig(LoadConfigInput{
		WorkDirOverride: workDir,
		ConfigPath:      tc.configPath,
		EnvVars:         map[string]string{"XDG_CONFIG_HOME": xdgConfigHome},
	})

	if tc.wantErr != "" {
		if err == nil {
			t.Fatalf("want error containing %q, got nil", tc.wantErr)
		}

		if !strings.Contains(err.Error(), tc.wantErr) {
			t.Fatalf("want error containing %q, got %q", tc.wantErr, err.Error())
		}

		return
	}

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if diff := cmp.Diff(tc.want, got, cmpConfig); diff != "" {
		t.Errorf("Config mismatch (-want +got):\n%s", diff)
	}
}

// defaultCommands returns the default commands config for test expectations.
func defaultCommands() map[string]CommandRule {
	return map[string]CommandRule{
		"git": {Kind: CommandRulePreset, Value: "@git"},
	}
}

func boolPtr(b bool) *bool {
	return &b
}
