// Package settings persists the user's launcher preferences.
package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"pinion/internal/paths"
)

// LaunchMode controls whether a game starts for ordinary gameplay or with
// FineWine automation IPC and a temporary 16:9 windowed display override.
type LaunchMode string

const (
	LaunchModeNormal     LaunchMode = "normal"
	LaunchModeAutomation LaunchMode = "automation"

	CurrentSchemaVersion       = 1
	DefaultScriptingResolution = "1280x720"
	DefaultAllowedExes         = "Arknights.exe,Endfield.exe"

	// macOS struct sockaddr_un.sun_path is 104 bytes including the trailing NUL.
	// libfinewine_bridge enforces len(dir) + 25 < 104 for winemac-<pid>.sock.
	MaxSunPathBytes       = 103
	MaxAutomationDirBytes = 78
)

// ScriptingResolutionPresets lists the UI's curated 16:9 windowed resolutions.
var ScriptingResolutionPresets = []string{"1280x720", "1920x1080", "2560x1440"}

type GameSettings struct {
	LaunchMode          LaunchMode `json:"launch_mode,omitempty"`
	ScriptingResolution string     `json:"scripting_resolution,omitempty"`
}

type GamesSettings struct {
	Arknights         GameSettings `json:"arknights,omitzero"`
	ArknightsBilibili GameSettings `json:"arknights-bilibili,omitzero"`
	Endfield          GameSettings `json:"endfield,omitzero"`
}

type AutomationSettings struct {
	Dir         string `json:"dir,omitempty"`
	AllowedExes string `json:"allowed_exes,omitempty"`
}

type Settings struct {
	SchemaVersion     int                `json:"schema_version,omitempty"`
	DownloadDirectory string             `json:"download_directory"`
	ArknightsChannel  string             `json:"arknights_channel,omitempty"`
	Games             GamesSettings      `json:"games,omitzero"`
	Automation        AutomationSettings `json:"automation,omitzero"`
}

func ValidateLaunchMode(mode LaunchMode) error {
	switch mode {
	case "", LaunchModeNormal, LaunchModeAutomation:
		return nil
	default:
		return fmt.Errorf("invalid launch_mode %q: expected %q or %q", mode, LaunchModeNormal, LaunchModeAutomation)
	}
}

// ParseScriptingResolution validates a 16:9 landscape scripting resolution
// (>= 1280x720 with exact 1280x720 scaled-width parity required by MAA/MAAEnd).
func ParseScriptingResolution(raw string) (int, int, error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	wStr, hStr, ok := strings.Cut(trimmed, "x")
	if !ok || wStr == "" || hStr == "" || !isASCIIDigits(wStr) || !isASCIIDigits(hStr) {
		return 0, 0, fmt.Errorf("invalid scripting_resolution %q: expected <width>x<height>", raw)
	}
	w, errW := strconv.Atoi(wStr)
	h, errH := strconv.Atoi(hStr)
	if errW != nil || errH != nil || w <= 0 || h <= 0 {
		return 0, 0, fmt.Errorf("invalid scripting_resolution %q: dimensions must be positive integers", raw)
	}
	if w < 1280 || h < 720 {
		return 0, 0, fmt.Errorf("unsupported sub-720p scripting_resolution %dx%d: minimum is 1280x720", w, h)
	}
	if w <= h {
		return 0, 0, fmt.Errorf("unsupported non-landscape scripting_resolution %dx%d: width must exceed height", w, h)
	}
	target := 16.0 / 9.0
	ratio := float64(w) / float64(h)
	if math.Abs(ratio-target)/target > 0.02 {
		return 0, 0, fmt.Errorf("unsupported non-16:9 scripting_resolution %dx%d", w, h)
	}
	if int(math.Round(720.0*float64(w)/float64(h))) != 1280 {
		return 0, 0, fmt.Errorf("scripting_resolution %dx%d fails 1280x720 scaled-width parity", w, h)
	}
	return w, h, nil
}

func isASCIIDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// DefaultAutomationDir returns a short user-scoped path well within macOS's
// 104-byte sockaddr_un.sun_path limit (e.g. /tmp/fw-501).
func DefaultAutomationDir() string {
	return fmt.Sprintf("/tmp/fw-%d", os.Getuid())
}

// ValidateAutomationDirPath checks that an automation UDS directory path is
// absolute and short enough for <dir>/winemac-<pid>.sock within sun_path.
func ValidateAutomationDirPath(dir string) error {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return errors.New("automation directory path is empty")
	}
	if !filepath.IsAbs(trimmed) {
		return fmt.Errorf("automation directory %q must be an absolute path", dir)
	}
	cleaned := filepath.Clean(trimmed)
	if len(cleaned) > MaxAutomationDirBytes || len(cleaned)+len("/winemac-9999999.sock") > MaxSunPathBytes {
		return fmt.Errorf("automation directory %q exceeds macOS sun_path 104-byte limit (max dir length %d)", cleaned, MaxAutomationDirBytes)
	}
	return nil
}

// EnsureAutomationDir validates path length, creates the directory with mode
// 0700 if missing, and verifies that it is a real non-symlink directory owned
// by the current effective user with exact 0700 permissions.
func EnsureAutomationDir(dir string) (string, error) {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		trimmed = DefaultAutomationDir()
	}
	cleaned := filepath.Clean(trimmed)
	if err := ValidateAutomationDirPath(cleaned); err != nil {
		return "", err
	}
	info, err := os.Lstat(cleaned)
	if errors.Is(err, os.ErrNotExist) {
		if err := os.Mkdir(cleaned, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("create automation directory %q: %w", cleaned, err)
		}
		if err := os.Chmod(cleaned, 0o700); err != nil {
			return "", fmt.Errorf("chmod automation directory %q to 0700: %w", cleaned, err)
		}
		info, err = os.Lstat(cleaned)
	}
	if err != nil {
		return "", fmt.Errorf("inspect automation directory %q: %w", cleaned, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("automation directory %q must not be a symlink", cleaned)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("automation directory %q is not a directory", cleaned)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return "", fmt.Errorf("inspect ownership of automation directory %q", cleaned)
	}
	if st.Uid != uint32(os.Geteuid()) {
		return "", fmt.Errorf("automation directory %q is owned by uid %d, expected %d", cleaned, st.Uid, os.Geteuid())
	}
	if perm := info.Mode().Perm(); perm != 0o700 {
		return "", fmt.Errorf("automation directory %q must have mode 0700, got %04o", cleaned, perm)
	}
	return cleaned, nil
}

func (s Settings) Game(id string) (GameSettings, error) {
	switch id {
	case "arknights":
		return s.Games.Arknights, nil
	case "arknights-bilibili":
		return s.Games.ArknightsBilibili, nil
	case "endfield":
		return s.Games.Endfield, nil
	default:
		return GameSettings{}, fmt.Errorf("unknown game %q", id)
	}
}

func (s *Settings) SetGame(id string, cfg GameSettings) error {
	if err := ValidateLaunchMode(cfg.LaunchMode); err != nil {
		return err
	}
	if cfg.ScriptingResolution != "" {
		w, h, err := ParseScriptingResolution(cfg.ScriptingResolution)
		if err != nil {
			return err
		}
		cfg.ScriptingResolution = fmt.Sprintf("%dx%d", w, h)
	}
	switch id {
	case "arknights":
		s.Games.Arknights = cfg
	case "arknights-bilibili":
		s.Games.ArknightsBilibili = cfg
	case "endfield":
		s.Games.Endfield = cfg
	default:
		return fmt.Errorf("unknown game %q", id)
	}
	if s.SchemaVersion == 0 {
		s.SchemaVersion = CurrentSchemaVersion
	}
	return nil
}

func (s Settings) EffectiveLaunchMode(id string) (LaunchMode, error) {
	cfg, err := s.Game(id)
	if err != nil {
		return "", err
	}
	if err := ValidateLaunchMode(cfg.LaunchMode); err != nil {
		return "", err
	}
	if cfg.LaunchMode == "" {
		return LaunchModeNormal, nil
	}
	return cfg.LaunchMode, nil
}

func (s Settings) EffectiveScriptingResolution(id string) (string, error) {
	cfg, err := s.Game(id)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(cfg.ScriptingResolution) == "" {
		return DefaultScriptingResolution, nil
	}
	w, h, err := ParseScriptingResolution(cfg.ScriptingResolution)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%dx%d", w, h), nil
}

func (s Settings) EffectiveAutomationDir() string {
	if trimmed := strings.TrimSpace(s.Automation.Dir); trimmed != "" {
		return filepath.Clean(trimmed)
	}
	return DefaultAutomationDir()
}

func (s Settings) Validate() error {
	for _, entry := range []struct {
		id  string
		cfg GameSettings
	}{
		{"arknights", s.Games.Arknights},
		{"arknights-bilibili", s.Games.ArknightsBilibili},
		{"endfield", s.Games.Endfield},
	} {
		if err := ValidateLaunchMode(entry.cfg.LaunchMode); err != nil {
			return fmt.Errorf("game %s: %w", entry.id, err)
		}
		if entry.cfg.ScriptingResolution != "" {
			if _, _, err := ParseScriptingResolution(entry.cfg.ScriptingResolution); err != nil {
				return fmt.Errorf("game %s: %w", entry.id, err)
			}
		}
	}
	if strings.TrimSpace(s.Automation.Dir) != "" {
		if err := ValidateAutomationDirPath(s.Automation.Dir); err != nil {
			return err
		}
	}
	return nil
}

type Store struct {
	path string
}

func New(path string) *Store {
	return &Store{path: path}
}

func DefaultPath() (string, error) {
	layout, err := paths.Resolve()
	if err != nil {
		return "", fmt.Errorf("locate settings directory: %w", err)
	}
	return filepath.Join(layout.Data, "settings.json"), nil
}

// ValidateDirectory returns a clean absolute path after verifying that the
// existing directory accepts a temporary file. It does not create game folders.
func ValidateDirectory(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", errors.New("download directory is empty")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve download directory: %w", err)
	}
	info, err := os.Stat(absolute)
	if err != nil {
		return "", fmt.Errorf("inspect download directory: %w", err)
	}
	if !info.IsDir() {
		return "", errors.New("download path is not a directory")
	}
	probe, err := os.CreateTemp(absolute, ".gryph-write-check-*")
	if err != nil {
		return "", fmt.Errorf("download directory is not writable: %w", err)
	}
	closeErr := probe.Close()
	removeErr := os.Remove(probe.Name())
	if err := errors.Join(closeErr, removeErr); err != nil {
		return "", fmt.Errorf("clean up download directory check: %w", err)
	}
	return absolute, nil
}

// Load does not create a configuration file or validate saved directories.
// A previously selected disk may be disconnected when the launcher starts.
func (s *Store) Load() (Settings, error) {
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return Settings{}, nil
	}
	if err != nil {
		return Settings{}, fmt.Errorf("read settings: %w", err)
	}
	var settings *Settings
	if err := json.Unmarshal(data, &settings); err != nil {
		return Settings{}, fmt.Errorf("decode settings: %w", err)
	}
	if settings == nil {
		return Settings{}, errors.New("decode settings: expected an object")
	}
	if err := settings.Validate(); err != nil {
		return Settings{}, fmt.Errorf("validate settings: %w", err)
	}
	return *settings, nil
}

// Save atomically replaces the settings file after validating the selected
// directory and launch mode configuration. An empty directory clears the user's selection.
func (s *Store) Save(settings Settings) error {
	if settings.DownloadDirectory != "" {
		directory, err := ValidateDirectory(settings.DownloadDirectory)
		if err != nil {
			return err
		}
		settings.DownloadDirectory = directory
	}
	return s.save(settings)
}

// UpdateArknightsChannel preserves the saved directory even if its disk is
// disconnected. Callers serialize this read-modify-write with other writers.
func (s *Store) UpdateArknightsChannel(game string) error {
	prefs, err := s.Load()
	if err != nil {
		return err
	}
	prefs.ArknightsChannel = game
	return s.save(prefs)
}

func (s *Store) save(settings Settings) error {
	if err := settings.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(settings.Automation.Dir) != "" {
		settings.Automation.Dir = filepath.Clean(strings.TrimSpace(settings.Automation.Dir))
	}
	if settings.SchemaVersion == 0 && (settings.Games != (GamesSettings{}) || settings.Automation != (AutomationSettings{})) {
		settings.SchemaVersion = CurrentSchemaVersion
	}
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return fmt.Errorf("encode settings: %w", err)
	}
	data = append(data, '\n')
	directory := filepath.Dir(s.path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return fmt.Errorf("create settings directory: %w", err)
	}
	file, err := os.CreateTemp(directory, ".settings-*")
	if err != nil {
		return fmt.Errorf("create temporary settings: %w", err)
	}
	temporary := file.Name()
	defer os.Remove(temporary)
	if _, err := file.Write(data); err != nil {
		return errors.Join(fmt.Errorf("write settings: %w", err), file.Close())
	}
	if err := file.Sync(); err != nil {
		return errors.Join(fmt.Errorf("sync settings: %w", err), file.Close())
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close settings: %w", err)
	}
	if err := os.Rename(temporary, s.path); err != nil {
		return fmt.Errorf("replace settings: %w", err)
	}
	return nil
}
