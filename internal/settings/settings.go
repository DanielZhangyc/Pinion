// Package settings persists the user's launcher preferences.
package settings

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// LaunchMode controls whether a game starts for ordinary gameplay or with
// FineWine automation IPC and a temporary 16:9 windowed display override.
type LaunchMode string

const (
	LaunchModeNormal     LaunchMode = "normal"
	LaunchModeAutomation LaunchMode = "automation"

	ArknightsChannelOfficial = "arknights"
	ArknightsChannelBilibili = "arknights-bilibili"

	EndfieldBackendDXMT   = "dxmt"
	EndfieldBackendVulkan = "vulkan"

	EndfieldMetalFXOff     = "off"
	EndfieldMetalFXSpatial = "spatial"
	EndfieldMetalFXNVExt   = "nvext"

	EndfieldFrameCapUnlimited = 0
	EndfieldFrameCap60        = 60
	EndfieldFrameCap120       = 120

	DefaultScriptingResolution = "1280x720"

	// macOS struct sockaddr_un.sun_path is 104 bytes including the trailing NUL.
	// libfinewine_bridge enforces len(dir) + 25 < 104 for winemac-<pid>.sock.
	MaxSunPathBytes       = 103
	MaxAutomationDirBytes = 78

	// AccentColorAuto instructs Pinion to automatically adapt its accent color to
	// the active game (Arknights Cyan / Endfield Yellow).
	AccentColorAuto = "auto"
)

// ScriptingResolutionPresets lists the UI's curated 16:9 windowed resolutions.
var ScriptingResolutionPresets = []string{"1280x720", "1920x1080", "2560x1440"}

type DownloadsSettings struct {
	Directory string `json:"directory,omitempty"`
}

type AppearanceSettings struct {
	AccentColor string `json:"accent_color,omitempty"`
}

type GameSettings struct {
	LaunchMode          LaunchMode `json:"launch_mode,omitempty"`
	ScriptingResolution string     `json:"scripting_resolution,omitempty"`
}

type GamesSettings struct {
	ArknightsChannel  string            `json:"arknights_channel,omitempty"`
	EndfieldGraphics  *EndfieldGraphics `json:"endfield_graphics,omitempty"`
	Arknights         GameSettings      `json:"arknights,omitzero"`
	ArknightsBilibili GameSettings      `json:"arknights-bilibili,omitzero"`
	Endfield          GameSettings      `json:"endfield,omitzero"`
}

// EndfieldGraphics is validated on use so unrelated updates preserve invalid choices.
type EndfieldGraphics struct {
	Backend    string `json:"backend,omitempty"`
	FrameCap   *int   `json:"frame_cap,omitempty"`
	MetalFX    string `json:"metalfx,omitempty"`
	RetinaMode *bool  `json:"retina_mode,omitempty"`
	MetalHUD   bool   `json:"metal_hud,omitempty"`
	WineDebug  bool   `json:"wine_debug,omitempty"`
}

type ResolvedEndfieldGraphics struct {
	Backend    string
	FrameCap   int
	MetalFX    string
	RetinaMode bool
	MetalHUD   bool
	WineDebug  bool
}

func DefaultEndfieldGraphics() ResolvedEndfieldGraphics {
	return ResolvedEndfieldGraphics{
		Backend:    EndfieldBackendVulkan,
		FrameCap:   EndfieldFrameCapUnlimited,
		MetalFX:    EndfieldMetalFXOff,
		RetinaMode: true,
	}
}

func (g *EndfieldGraphics) Resolve() (ResolvedEndfieldGraphics, error) {
	r := DefaultEndfieldGraphics()
	if g == nil {
		return r, nil
	}
	if g.Backend != "" {
		r.Backend = g.Backend
	}
	if g.FrameCap != nil {
		r.FrameCap = *g.FrameCap
	}
	if g.MetalFX != "" {
		r.MetalFX = g.MetalFX
	}
	if g.RetinaMode != nil {
		r.RetinaMode = *g.RetinaMode
	}
	r.MetalHUD = g.MetalHUD
	r.WineDebug = g.WineDebug
	return r, r.Validate()
}

func (r ResolvedEndfieldGraphics) Validate() error {
	switch r.Backend {
	case EndfieldBackendDXMT, EndfieldBackendVulkan:
	default:
		return fmt.Errorf("invalid games.endfield_graphics.backend: %q", r.Backend)
	}
	switch r.FrameCap {
	case EndfieldFrameCapUnlimited, EndfieldFrameCap60, EndfieldFrameCap120:
	default:
		return fmt.Errorf("invalid games.endfield_graphics.frame_cap: %d", r.FrameCap)
	}
	switch r.MetalFX {
	case EndfieldMetalFXOff, EndfieldMetalFXSpatial, EndfieldMetalFXNVExt:
	default:
		return fmt.Errorf("invalid games.endfield_graphics.metalfx: %q", r.MetalFX)
	}
	return nil
}

func (r ResolvedEndfieldGraphics) Persisted() *EndfieldGraphics {
	return &EndfieldGraphics{
		Backend:    r.Backend,
		FrameCap:   &r.FrameCap,
		MetalFX:    r.MetalFX,
		RetinaMode: &r.RetinaMode,
		MetalHUD:   r.MetalHUD,
		WineDebug:  r.WineDebug,
	}
}

func (g *EndfieldGraphics) Clone() *EndfieldGraphics {
	if g == nil {
		return nil
	}
	clone := *g
	if g.FrameCap != nil {
		clone.FrameCap = new(*g.FrameCap)
	}
	if g.RetinaMode != nil {
		clone.RetinaMode = new(*g.RetinaMode)
	}
	return &clone
}

type AutomationSettings struct {
	Dir string `json:"dir,omitempty"`
}

type Settings struct {
	SchemaVersion int                `json:"schema_version"`
	Downloads     DownloadsSettings  `json:"downloads,omitzero"`
	Appearance    AppearanceSettings `json:"appearance,omitzero"`
	Games         GamesSettings      `json:"games,omitzero"`
	Automation    AutomationSettings `json:"automation,omitzero"`
}

// Default returns a zero-preference Settings stamped with CurrentSchemaVersion.
func Default() Settings {
	return Settings{SchemaVersion: CurrentSchemaVersion}
}

// ValidateArknightsChannel checks that the persisted Arknights distribution
// selection is empty (default) or a supported Arknights channel ID.
func ValidateArknightsChannel(channel string) error {
	switch channel {
	case "", ArknightsChannelOfficial, ArknightsChannelBilibili:
		return nil
	default:
		return fmt.Errorf("invalid arknights_channel %q: expected %q or %q", channel, ArknightsChannelOfficial, ArknightsChannelBilibili)
	}
}

// NormalizeAccentColor validates an optional persisted accent setting:
// empty (default), "auto" (per-game adaptive), or "#rrggbb" hex.
func NormalizeAccentColor(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if strings.EqualFold(trimmed, AccentColorAuto) {
		return AccentColorAuto, nil
	}
	if len(trimmed) != 7 || trimmed[0] != '#' {
		return "", fmt.Errorf("invalid accent_color %q: expected \"auto\" or #RRGGBB", raw)
	}
	for i := 1; i < 7; i++ {
		c := trimmed[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return "", fmt.Errorf("invalid accent_color %q: expected \"auto\" or #RRGGBB", raw)
		}
	}
	return strings.ToLower(trimmed), nil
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
	if s == "" {
		return false
	}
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
	switch {
	case s.SchemaVersion < 0:
		return fmt.Errorf("%w: %d", ErrInvalidSchemaVersion, s.SchemaVersion)
	case s.SchemaVersion > CurrentSchemaVersion:
		return &UnsupportedVersionError{Found: s.SchemaVersion, Supported: CurrentSchemaVersion}
	case s.SchemaVersion != 0 && s.SchemaVersion != CurrentSchemaVersion:
		return fmt.Errorf("%w: expected %d, got %d", ErrInvalidSchemaVersion, CurrentSchemaVersion, s.SchemaVersion)
	}
	if err := ValidateArknightsChannel(s.Games.ArknightsChannel); err != nil {
		return err
	}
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
	if _, err := NormalizeAccentColor(s.Appearance.AccentColor); err != nil {
		return err
	}
	return nil
}

func normalizeGameSettings(id string, cfg GameSettings) (GameSettings, error) {
	if err := ValidateLaunchMode(cfg.LaunchMode); err != nil {
		return GameSettings{}, fmt.Errorf("game %s: %w", id, err)
	}
	if cfg.ScriptingResolution != "" {
		w, h, err := ParseScriptingResolution(cfg.ScriptingResolution)
		if err != nil {
			return GameSettings{}, fmt.Errorf("game %s: %w", id, err)
		}
		cfg.ScriptingResolution = fmt.Sprintf("%dx%d", w, h)
	}
	return cfg, nil
}

func normalizeSettings(s *Settings) error {
	n := *s
	if n.SchemaVersion == 0 {
		n.SchemaVersion = CurrentSchemaVersion
	}
	if err := n.Validate(); err != nil {
		return err
	}
	accent, err := NormalizeAccentColor(n.Appearance.AccentColor)
	if err != nil {
		return err
	}
	n.Appearance.AccentColor = accent
	if trimmed := strings.TrimSpace(n.Automation.Dir); trimmed != "" {
		n.Automation.Dir = filepath.Clean(trimmed)
	} else {
		n.Automation.Dir = ""
	}
	for _, entry := range []struct {
		id  string
		dst *GameSettings
	}{
		{"arknights", &n.Games.Arknights},
		{"arknights-bilibili", &n.Games.ArknightsBilibili},
		{"endfield", &n.Games.Endfield},
	} {
		normalized, err := normalizeGameSettings(entry.id, *entry.dst)
		if err != nil {
			return err
		}
		*entry.dst = normalized
	}
	if err := n.Validate(); err != nil {
		return err
	}
	*s = n
	return nil
}
