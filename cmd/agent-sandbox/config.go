package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/spf13/pflag"
	"github.com/tailscale/hujson"
)

// LoadConfigInput holds the inputs for LoadConfig.
type LoadConfigInput struct {
	WorkDirOverride string
	ConfigPath      string
	EnvVars         map[string]string
	CLIFlags        *pflag.FlagSet
}

// Config holds the application configuration.
type Config struct {
	Network    *bool                    `json:"network,omitempty"`
	Docker     *bool                    `json:"docker,omitempty"`
	Limits     systemdScopeLimitsConfig `json:"limits"`
	Filesystem FilesystemConfig         `json:"filesystem"`
	Commands   map[string]CommandRule   `json:"commands,omitempty"`

	// Resolved (not serialized)
	EffectiveCwd string `json:"-"`

	// LoadedConfigFiles tracks which config files were loaded (for debug output).
	// Key is the config type (global, project, explicit), value is the path.
	LoadedConfigFiles map[string]string `json:"-"`

	// Source-tracked filesystem paths for correct debug output labeling.
	// These are populated during config loading to preserve path sources.
	GlobalFilesystem  FilesystemConfig `json:"-"`
	ProjectFilesystem FilesystemConfig `json:"-"`
	CLIFilesystem     FilesystemConfig `json:"-"`
}

// FilesystemConfig holds filesystem access rules.
type FilesystemConfig struct {
	Presets []string `json:"presets,omitempty"`
	Ro      []string `json:"ro,omitempty"`
	Rw      []string `json:"rw,omitempty"`
	Exclude []string `json:"exclude,omitempty"`
	// Devices are device nodes under /dev exposed with device access (bwrap
	// --dev-bind). An rw bind is mounted nodev, so a device listed there is
	// visible but cannot be opened.
	Devices []string `json:"devices,omitempty"`
}

// systemdScopeLimitsConfig holds optional recursive process-tree limits.
// When any field is set, agent-sandbox re-execs itself inside a systemd user
// scope before starting bwrap, so the limit applies to agent-sandbox, bwrap,
// and the sandboxed command tree.
type systemdScopeLimitsConfig struct {
	Memory string `json:"memory,omitempty"`
	Swap   string `json:"swap,omitempty"`
	Tasks  uint64 `json:"tasks,omitempty"`
	CPU    string `json:"cpu,omitempty"`
}

// CommandRuleKind represents the type of command wrapper rule.
type CommandRuleKind int

const (
	// CommandRuleExplicitAllow allows the command to run without any wrapper (true in config).
	// Useful to override a block from a previous config layer (e.g., project config
	// sets "rm": true to re-enable a command blocked by global config).
	CommandRuleExplicitAllow CommandRuleKind = iota + 1
	// CommandRuleBlock prevents the command from running (false in config).
	CommandRuleBlock
	// CommandRulePreset uses a built-in smart wrapper ("@git" in config).
	CommandRulePreset
	// CommandRuleScript uses a custom wrapper script ("/path/to/script" in config).
	CommandRuleScript
)

// CommandRule represents a command wrapper configuration.
// It can be a boolean (true = raw, false = block) or a string
// (starting with @ = preset, otherwise = script path).
type CommandRule struct {
	Kind  CommandRuleKind
	Value string // used for Preset (e.g., "@git") and Script (e.g., "/path/to/wrapper")
}

const errInvalidCommandPresetMessage = "command preset can only be used for its matching command"

// UnmarshalJSON implements custom JSON unmarshaling for commandRule.
// Accepts boolean or string values as per spec.
func (r *CommandRule) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		return fmt.Errorf("command rule must be boolean or string: got %s", string(data))
	}

	var strVal string

	err := json.Unmarshal(data, &strVal)
	if err == nil {
		if strings.HasPrefix(strVal, "@") {
			r.Kind = CommandRulePreset
			r.Value = strVal
		} else {
			r.Kind = CommandRuleScript
			r.Value = strVal
		}

		return nil
	}

	var boolVal bool

	err = json.Unmarshal(data, &boolVal)
	if err == nil {
		if boolVal {
			r.Kind = CommandRuleExplicitAllow
		} else {
			r.Kind = CommandRuleBlock
		}

		r.Value = ""

		return nil
	}

	return fmt.Errorf("command rule must be boolean or string: got %s", string(data))
}

// MarshalJSON implements custom JSON marshaling for commandRule.
func (r CommandRule) MarshalJSON() ([]byte, error) {
	var val any

	switch r.Kind {
	case CommandRuleExplicitAllow:
		val = true
	case CommandRuleBlock:
		val = false
	case CommandRulePreset, CommandRuleScript:
		val = r.Value
	default:
		val = nil
	}

	data, err := json.Marshal(val)
	if err != nil {
		return nil, fmt.Errorf("marshaling command rule: %w", err)
	}

	return data, nil
}

// Each config location has exactly one file name. Config files are JSONC
// (comments and trailing commas allowed via tailscale/hujson).
const (
	globalConfigFileName  = "config.jsonc"
	projectConfigFileName = ".agent-sandbox.jsonc"

	// Earlier versions also read these .json names. LoadConfig refuses to
	// start when one exists; see loadOptionalConfigFile.
	globalConfigLegacyFileName  = "config.json"
	projectConfigLegacyFileName = ".agent-sandbox.json"
)

// LoadConfig loads configuration with the following precedence (later overrides earlier):
//  1. Built-in defaults
//  2. Global config: $XDG_CONFIG_HOME/agent-sandbox/config.jsonc
//     (defaults to ~/.config/agent-sandbox/) - always loaded if exists
//  3. Project config OR --config path (not both):
//     - Without --config: .agent-sandbox.jsonc in workDir
//     - With --config: uses that path instead of project config
//
// A legacy .json file at the global location, or at the project location when
// the project config is used, is an error.
func LoadConfig(input LoadConfigInput) (Config, error) {
	workDir := input.WorkDirOverride
	if workDir == "" {
		var err error

		workDir, err = os.Getwd()
		if err != nil {
			return Config{}, fmt.Errorf("cannot get working directory: %w", err)
		}
	}

	if !filepath.IsAbs(workDir) {
		cwd, err := os.Getwd()
		if err != nil {
			return Config{}, fmt.Errorf("cannot get working directory: %w", err)
		}

		workDir = filepath.Join(cwd, workDir)
	}

	cfg := DefaultConfig()
	cfg.LoadedConfigFiles = make(map[string]string)

	globalConfigDir, err := getGlobalConfigDir(input.EnvVars)
	if err != nil {
		return Config{}, err
	}

	globalConfigPath := filepath.Join(globalConfigDir, globalConfigFileName)

	globalCfg, globalFound, err := loadOptionalConfigFile(
		globalConfigPath,
		filepath.Join(globalConfigDir, globalConfigLegacyFileName),
	)
	if err != nil {
		return Config{}, err
	}

	if globalFound {
		// Store global filesystem paths separately for source tracking
		cfg.GlobalFilesystem = globalCfg.Filesystem
		cfg = mergeConfigs(&cfg, &globalCfg)
		cfg.LoadedConfigFiles["global"] = globalConfigPath
	}

	if input.ConfigPath != "" {
		configPath := input.ConfigPath
		if !filepath.IsAbs(configPath) {
			configPath = filepath.Join(workDir, configPath)
		}

		explicitCfg, parseErr := parseConfigFile(configPath)
		if parseErr != nil {
			return Config{}, parseErr
		}

		// Store explicit config filesystem paths as "project" for source tracking
		cfg.ProjectFilesystem = explicitCfg.Filesystem
		cfg = mergeConfigs(&cfg, &explicitCfg)
		cfg.LoadedConfigFiles["explicit"] = configPath
	} else {
		projectConfigPath := filepath.Join(workDir, projectConfigFileName)

		projectCfg, projectFound, loadErr := loadOptionalConfigFile(
			projectConfigPath,
			filepath.Join(workDir, projectConfigLegacyFileName),
		)
		if loadErr != nil {
			return Config{}, loadErr
		}

		if projectFound {
			// Store project filesystem paths separately for source tracking
			cfg.ProjectFilesystem = projectCfg.Filesystem
			cfg = mergeConfigs(&cfg, &projectCfg)
			cfg.LoadedConfigFiles["project"] = projectConfigPath
		}
	}

	cfg.EffectiveCwd = workDir

	if input.CLIFlags != nil {
		err = applyCLIFlags(&cfg, input.CLIFlags)
		if err != nil {
			return Config{}, err
		}
	}

	err = validateCommandRules(cfg.Commands)
	if err != nil {
		return Config{}, err
	}

	err = validateDevices(cfg.Filesystem.Devices)
	if err != nil {
		return Config{}, err
	}

	return cfg, nil
}

// --- internal helpers ---

// DefaultConfig returns the default configuration.
func DefaultConfig() Config {
	t, f := true, false

	return Config{
		Network: &t,
		Docker:  &f,
		Commands: map[string]CommandRule{
			"git": {Kind: CommandRulePreset, Value: "@git"},
		},
	}
}

// applyCLIFlags applies CLI flag overrides to the config.
// This is the final layer of config merging (highest precedence).
func applyCLIFlags(cfg *Config, flags *pflag.FlagSet) error {
	if flags.Changed("network") {
		val, _ := flags.GetBool("network")
		cfg.Network = &val
	}

	if flags.Changed("docker") {
		val, _ := flags.GetBool("docker")
		cfg.Docker = &val
	}

	if flags.Changed("memory") {
		cfg.Limits.Memory, _ = flags.GetString("memory")
	}

	if flags.Changed("swap") {
		cfg.Limits.Swap, _ = flags.GetString("swap")
	}

	if flags.Changed("tasks") {
		cfg.Limits.Tasks, _ = flags.GetUint64("tasks")
	}

	if flags.Changed("cpu") {
		cfg.Limits.CPU, _ = flags.GetString("cpu")
	}

	// Extract and store CLI filesystem paths for source tracking
	var ro, rw, exclude, devices []string
	if flags.Changed("ro") {
		ro, _ = flags.GetStringArray("ro")
	}

	if flags.Changed("rw") {
		rw, _ = flags.GetStringArray("rw")
	}

	if flags.Changed("exclude") {
		exclude, _ = flags.GetStringArray("exclude")
	}

	if flags.Changed("device") {
		devices, _ = flags.GetStringArray("device")
	}

	cfg.CLIFilesystem = FilesystemConfig{Ro: ro, Rw: rw, Exclude: exclude, Devices: devices}
	cfg.Filesystem.Ro = append(cfg.Filesystem.Ro, ro...)
	cfg.Filesystem.Rw = append(cfg.Filesystem.Rw, rw...)
	cfg.Filesystem.Exclude = append(cfg.Filesystem.Exclude, exclude...)
	cfg.Filesystem.Devices = append(cfg.Filesystem.Devices, devices...)

	if flags.Changed("cmd") {
		cmdVals, _ := flags.GetStringArray("cmd")

		if cfg.Commands == nil {
			cfg.Commands = make(map[string]CommandRule)
		}

		for _, v := range cmdVals {
			err := parseCmdFlag(cfg.Commands, v)
			if err != nil {
				return err
			}
		}
	}

	return nil
}

// parseCmdFlag parses a single --cmd KEY=VALUE flag and adds it to the commands map.
// Supports comma-separated values: --cmd git=true,rm=false.
func parseCmdFlag(commands map[string]CommandRule, value string) error {
	pairs := strings.SplitSeq(value, ",")

	for pair := range pairs {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}

		key, val, ok := strings.Cut(pair, "=")
		if !ok {
			return fmt.Errorf("invalid --cmd format: expected KEY=VALUE, got %q", pair)
		}

		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)

		if key == "" {
			return fmt.Errorf("invalid --cmd format: empty key in %q", pair)
		}

		var rule CommandRule

		switch val {
		case "true":
			rule = CommandRule{Kind: CommandRuleExplicitAllow}
		case "false":
			rule = CommandRule{Kind: CommandRuleBlock}
		default:
			if strings.HasPrefix(val, "@") {
				rule = CommandRule{Kind: CommandRulePreset, Value: val}
			} else {
				rule = CommandRule{Kind: CommandRuleScript, Value: val}
			}
		}

		commands[key] = rule
	}

	return nil
}

// validateDevices checks that every device entry names a device node under
// /dev. Device access must not become a way to mount a directory with device
// access: a directory would bring every device node below it. A missing path
// is accepted and skipped at mount time, as missing ro/rw paths are.
func validateDevices(paths []string) error {
	for _, p := range paths {
		if !filepath.IsAbs(p) || !strings.HasPrefix(filepath.Clean(p), "/dev/") {
			return fmt.Errorf("device %q: must be an absolute path under /dev/", p)
		}

		info, err := os.Stat(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}

		if err != nil {
			return fmt.Errorf("device %q: %w", p, err)
		}

		if info.Mode()&os.ModeDevice == 0 {
			return fmt.Errorf("device %q: not a device node", p)
		}
	}

	return nil
}

// validateCommandRules checks that command presets are used correctly.
// For example, @git can only be used with the "git" command.
func validateCommandRules(commands map[string]CommandRule) error {
	for cmdName, rule := range commands {
		if rule.Kind != CommandRulePreset {
			continue
		}

		presetCmd := strings.TrimPrefix(rule.Value, "@")
		if cmdName != presetCmd {
			return fmt.Errorf("%s: %s preset can only be used for '%s' command, not '%s'",
				errInvalidCommandPresetMessage, rule.Value, presetCmd, cmdName)
		}
	}

	return nil
}

// loadOptionalConfigFile loads the config file at path and reports whether it
// exists. A missing file is not an error.
//
// legacyPath is the .json name that earlier versions read at the same
// location. When anything exists there, loading fails instead of ignoring
// it: the file could hold ro or exclude rules, and ignoring them would widen
// the sandbox. A sandboxed process can create a legacy project config, so the
// error asks the user to check the file before renaming it.
func loadOptionalConfigFile(path, legacyPath string) (Config, bool, error) {
	_, err := os.Lstat(legacyPath)
	if err == nil {
		return Config{}, false, fmt.Errorf("%s: .json config files are no longer read; check its contents, then rename it to %s", legacyPath, path)
	}

	if !errors.Is(err, os.ErrNotExist) {
		return Config{}, false, fmt.Errorf("checking for legacy config %s: %w", legacyPath, err)
	}

	cfg, err := parseConfigFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Config{}, false, nil
	}

	if err != nil {
		return Config{}, false, err
	}

	return cfg, true, nil
}

// projectConfigPlaceholder is the content of a project config that
// createProjectConfigPlaceholder creates. The comment tells the user why the
// file appeared, and {} changes nothing.
const projectConfigPlaceholder = "// Created by agent-sandbox so that sandboxed processes cannot create a project config here. Edit it to configure this directory.\n{}\n"

// createProjectConfigPlaceholder creates the project config in workDir when
// it is missing.
//
// newSandbox mounts the project config read-only, but a read-only mount needs
// an existing file. Without one, a sandboxed process could create the config
// and loosen the sandbox for the next launch in workDir. A workDir that the
// user cannot write to is skipped, because a sandboxed process cannot write
// to it either.
func createProjectConfigPlaceholder(workDir string, debug *DebugLogger) error {
	path := filepath.Join(workDir, projectConfigFileName)

	// O_EXCL leaves an existing file, directory or symlink untouched.
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)

	switch {
	case errors.Is(err, fs.ErrExist):
		return nil

	case errors.Is(err, fs.ErrPermission), errors.Is(err, syscall.EROFS):
		if debug != nil {
			debug.Logf("project config placeholder: skipped, %s is not writable", workDir)
		}

		return nil

	case err != nil:
		return fmt.Errorf("creating project config placeholder %s: %w", path, err)
	}

	_, err = file.WriteString(projectConfigPlaceholder)

	return errors.Join(err, file.Close())
}

// parseConfigFile loads and parses a JSONC config file.
// Returns an error if the config contains unknown fields.
func parseConfigFile(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("reading config %s: %w", path, err)
	}

	// Standardize JSONC to JSON (strips comments and trailing commas)
	standardized, err := hujson.Standardize(data)
	if err != nil {
		return Config{}, fmt.Errorf("parsing config %s: %w", path, err)
	}

	var cfg Config

	decoder := json.NewDecoder(bytes.NewReader(standardized))
	decoder.DisallowUnknownFields()

	err = decoder.Decode(&cfg)
	if err != nil {
		return Config{}, fmt.Errorf("parsing config %s: %w", path, err)
	}

	return cfg, nil
}

// mergeConfigs merges override into base, with override taking precedence.
// Empty/zero values in override do not override base values.
// Note: LoadedConfigFiles from base is preserved (caller updates it after merge).
func mergeConfigs(base, override *Config) Config {
	result := *base

	// Preserve LoadedConfigFiles map from base (it's updated by caller)
	if base.LoadedConfigFiles != nil {
		result.LoadedConfigFiles = base.LoadedConfigFiles
	}

	if override.Network != nil {
		result.Network = override.Network
	}

	if override.Docker != nil {
		result.Docker = override.Docker
	}

	if override.Limits.Memory != "" {
		result.Limits.Memory = override.Limits.Memory
	}

	if override.Limits.Swap != "" {
		result.Limits.Swap = override.Limits.Swap
	}

	if override.Limits.Tasks != 0 {
		result.Limits.Tasks = override.Limits.Tasks
	}

	if override.Limits.CPU != "" {
		result.Limits.CPU = override.Limits.CPU
	}

	// Merge filesystem config: arrays are concatenated per spec
	// Order matters: base paths first, then override paths (for specificity tie-breaking)
	result.Filesystem.Presets = append(result.Filesystem.Presets, override.Filesystem.Presets...)
	result.Filesystem.Ro = append(result.Filesystem.Ro, override.Filesystem.Ro...)
	result.Filesystem.Rw = append(result.Filesystem.Rw, override.Filesystem.Rw...)
	result.Filesystem.Exclude = append(result.Filesystem.Exclude, override.Filesystem.Exclude...)
	result.Filesystem.Devices = append(result.Filesystem.Devices, override.Filesystem.Devices...)

	// Merge commands map (later values override earlier for same key)
	if len(override.Commands) > 0 {
		if result.Commands == nil {
			result.Commands = make(map[string]CommandRule)
		}

		maps.Copy(result.Commands, override.Commands)
	}

	return result
}

// getGlobalConfigDir returns the directory that holds the global config.
// Uses env map for XDG_CONFIG_HOME instead of os.Getenv().
func getGlobalConfigDir(env map[string]string) (string, error) {
	if xdg, ok := env["XDG_CONFIG_HOME"]; ok && xdg != "" {
		return filepath.Join(xdg, "agent-sandbox"), nil
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("getting home directory: %w", err)
	}

	return filepath.Join(home, ".config", "agent-sandbox"), nil
}
