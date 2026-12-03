package launch

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"pinion/internal/settings"
	"pinion/internal/wine"
)

const (
	wineRegHeader = "WINE REGISTRY Version 2"

	ArknightsRegistryKey = `Software\HyperGryph\Arknights`
	EndfieldRegistryKey  = `Software\HyperGryph\Endfield`

	screenmanagerFullscreenPrefix    = "Screenmanager Is Fullscreen mode"
	screenmanagerAltFullscreenPrefix = "Screenmanager Fullscreen mode"
	screenmanagerWidthPrefix         = "Screenmanager Resolution Width"
	screenmanagerHeightPrefix        = "Screenmanager Resolution Height"
	screenmanagerWinWidthPrefix      = "Screenmanager Resolution Window Width"
	screenmanagerWinHeightPrefix     = "Screenmanager Resolution Window Height"
	screenmanagerUseNativePrefix     = "Screenmanager Resolution Use Native"

	videoFullscreenPrefix = "video_full_screen"
	videoWidthPrefix      = "video_resolution_width"
	videoHeightPrefix     = "video_resolution_height"

	defaultFullscreenKey      = "Screenmanager Is Fullscreen mode_h3981298716"
	defaultWidthKey           = "Screenmanager Resolution Width_h182942802"
	defaultHeightKey          = "Screenmanager Resolution Height_h2627697771"
	defaultVideoFullscreenKey = "video_full_screen_h1998742411"
	defaultVideoWidthKey      = "video_resolution_width_h583690364"
	defaultVideoHeightKey     = "video_resolution_height_h2517654917"

	// Modern Unity FullScreenMode enum: 0=ExclusiveFullScreen, 1=FullScreenWindow,
	// 2=MaximizedWindow, 3=Windowed.
	unityFullScreenModeWindowed uint32 = 3

	screenmanagerSnapshotFilename = ".pinion-screenmanager-snapshot.json"
)

func isManagedDisplayKey(name string) bool {
	return strings.HasPrefix(name, "Screenmanager") ||
		strings.HasPrefix(name, videoFullscreenPrefix) ||
		strings.HasPrefix(name, videoWidthPrefix) ||
		strings.HasPrefix(name, videoHeightPrefix)
}

// ScreenmanagerSnapshot records the exact Unity Screenmanager* DWORD entries
// present before Scripting Mode temporarily switches a game to 16:9 windowed.
type ScreenmanagerSnapshot struct {
	KeyPath        string            `json:"key_path"`
	SectionExisted bool              `json:"section_existed"`
	Keys           map[string]uint32 `json:"keys"`
}

type persistedSnapshot struct {
	Version  int                   `json:"version"`
	SHA256   string                `json:"sha256"`
	Snapshot ScreenmanagerSnapshot `json:"snapshot"`
}

type regEntry struct {
	name    string
	isDword bool
	dword   uint32
	rawLine string
}

type regSection struct {
	path             string
	timestamp        string
	hasTimestamp     bool
	metaLines        []string
	order            []string
	values           map[string]*regEntry
	trailingComments []string
}

type wineRegistry struct {
	headerLines []string
	sections    []*regSection
}

func normalizeRegPath(path string) string {
	trimmed := strings.Trim(strings.TrimSpace(path), `\`)
	for strings.Contains(trimmed, `\\`) {
		trimmed = strings.ReplaceAll(trimmed, `\\`, `\`)
	}
	return trimmed
}

func formatRegPath(path string) string {
	return strings.ReplaceAll(normalizeRegPath(path), `\`, `\\`)
}

func escapeWineRegString(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case 0:
			b.WriteString(`\0`)
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func unescapeWineRegString(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\\' && i+1 < len(raw) {
			switch raw[i+1] {
			case '\\':
				b.WriteByte('\\')
				i++
				continue
			case '"':
				b.WriteByte('"')
				i++
				continue
			case 'n':
				b.WriteByte('\n')
				i++
				continue
			case 'r':
				b.WriteByte('\r')
				i++
				continue
			case 't':
				b.WriteByte('\t')
				i++
				continue
			case '0':
				b.WriteByte(0)
				i++
				continue
			}
		}
		b.WriteByte(raw[i])
	}
	return b.String()
}

func splitRegAssignment(line string) (string, string, error) {
	if strings.HasPrefix(line, "@=") {
		return "@", line[2:], nil
	}
	if !strings.HasPrefix(line, `"`) {
		return "", "", fmt.Errorf("invalid registry assignment line: %q", line)
	}
	for i := 1; i < len(line); i++ {
		if line[i] == '\\' {
			i++
			continue
		}
		if line[i] == '"' {
			if i+1 < len(line) && line[i+1] == '=' {
				return unescapeWineRegString(line[1:i]), line[i+2:], nil
			}
			return "", "", fmt.Errorf("expected '=' after registry value name: %q", line)
		}
	}
	return "", "", fmt.Errorf("unterminated registry value name: %q", line)
}

func parseSectionHeader(line string) (path, timestamp string, hasTimestamp, ok bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "[") {
		return "", "", false, false
	}
	end := strings.IndexByte(trimmed, ']')
	if end <= 1 {
		return "", "", false, false
	}
	path = normalizeRegPath(trimmed[1:end])
	rest := strings.TrimSpace(trimmed[end+1:])
	if rest != "" {
		if _, err := strconv.ParseInt(rest, 10, 64); err != nil {
			return "", "", false, false
		}
		return path, rest, true, true
	}
	return path, "", false, true
}

func parseWineRegistry(raw []byte) (*wineRegistry, error) {
	if bytes.HasPrefix(raw, []byte{0xff, 0xfe}) || bytes.HasPrefix(raw, []byte{0xfe, 0xff}) {
		return nil, errors.New("user.reg must be UTF-8 without UTF-16 BOM")
	}
	if bytes.HasPrefix(raw, []byte{0xef, 0xbb, 0xbf}) {
		return nil, errors.New("user.reg must not contain a UTF-8 BOM")
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 || lines[0] != wineRegHeader {
		return nil, fmt.Errorf("invalid Wine registry header: expected %q", wineRegHeader)
	}

	reg := &wineRegistry{}
	var current *regSection

	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if secPath, ts, hasTS, ok := parseSectionHeader(line); ok {
			current = &regSection{
				path:         secPath,
				timestamp:    ts,
				hasTimestamp: hasTS,
				values:       make(map[string]*regEntry),
			}
			reg.sections = append(reg.sections, current)
			continue
		}
		if current == nil {
			reg.headerLines = append(reg.headerLines, line)
			continue
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			current.metaLines = append(current.metaLines, line)
			continue
		}
		if strings.HasPrefix(trimmed, ";") {
			current.trailingComments = append(current.trailingComments, line)
			continue
		}

		acc := []string{line}
		for strings.HasSuffix(acc[len(acc)-1], `\`) && i+1 < len(lines) {
			i++
			acc = append(acc, lines[i])
		}
		logical := strings.Join(acc, "\n")
		name, rhs, err := splitRegAssignment(logical)
		if err != nil {
			return nil, err
		}
		entry := &regEntry{name: name, rawLine: logical}
		rhsTrim := strings.TrimSpace(rhs)
		if strings.HasPrefix(rhsTrim, "dword:") {
			val, err := strconv.ParseUint(strings.TrimPrefix(rhsTrim, "dword:"), 16, 32)
			if err == nil {
				entry.isDword = true
				entry.dword = uint32(val)
			}
		}
		if _, exists := current.values[name]; !exists {
			current.order = append(current.order, name)
		}
		current.values[name] = entry
	}
	return reg, nil
}

func (r *wineRegistry) format() []byte {
	lines := append([]string(nil), r.headerLines...)
	if len(lines) == 0 || lines[0] != wineRegHeader {
		lines = append([]string{wineRegHeader}, lines...)
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	for _, sec := range r.sections {
		lines = append(lines, "")
		header := "[" + formatRegPath(sec.path) + "]"
		if sec.hasTimestamp {
			header += " " + sec.timestamp
		}
		lines = append(lines, header)
		lines = append(lines, sec.metaLines...)
		for _, name := range sec.order {
			entry, ok := sec.values[name]
			if !ok {
				continue
			}
			if entry.rawLine != "" {
				lines = append(lines, entry.rawLine)
			} else {
				lines = append(lines, formatDwordLine(entry.name, entry.dword))
			}
		}
		lines = append(lines, sec.trailingComments...)
	}
	return []byte(strings.Join(lines, "\n") + "\n")
}

func formatDwordLine(name string, value uint32) string {
	lhs := "@"
	if name != "@" {
		lhs = `"` + escapeWineRegString(name) + `"`
	}
	return fmt.Sprintf("%s=dword:%08x", lhs, value)
}

func (r *wineRegistry) getSection(keyPath string, create bool) *regSection {
	target := normalizeRegPath(keyPath)
	for _, sec := range r.sections {
		if strings.EqualFold(sec.path, target) {
			return sec
		}
	}
	if !create {
		return nil
	}
	sec := &regSection{
		path:         target,
		timestamp:    "1700000000",
		hasTimestamp: true,
		values:       make(map[string]*regEntry),
	}
	r.sections = append(r.sections, sec)
	return sec
}

func (r *wineRegistry) removeSection(keyPath string) {
	target := normalizeRegPath(keyPath)
	r.sections = slices.DeleteFunc(r.sections, func(sec *regSection) bool {
		return strings.EqualFold(sec.path, target)
	})
}

func (s *regSection) setDword(name string, value uint32) {
	if _, exists := s.values[name]; !exists {
		s.order = append(s.order, name)
	}
	s.values[name] = &regEntry{
		name:    name,
		isDword: true,
		dword:   value,
		rawLine: formatDwordLine(name, value),
	}
}

func (s *regSection) deleteKey(name string) {
	if _, exists := s.values[name]; !exists {
		return
	}
	delete(s.values, name)
	s.order = slices.DeleteFunc(s.order, func(k string) bool { return k == name })
}

// findScreenmanagerKey locates an active Unity Screenmanager value key by
// prefix while strictly excluding `Default` and `Default_h*` keys.
func (s *regSection) findScreenmanagerKey(prefix string) string {
	if _, ok := s.values[prefix]; ok {
		return prefix
	}
	hashedPrefix := prefix + "_h"
	for _, k := range s.order {
		if strings.HasPrefix(k, hashedPrefix) {
			return k
		}
	}
	for _, k := range s.order {
		if strings.HasPrefix(k, prefix) {
			suffix := k[len(prefix):]
			if !strings.Contains(strings.ToLower(prefix), "default") && strings.Contains(strings.ToLower(suffix), "default") {
				continue
			}
			return k
		}
	}
	return ""
}

func loadWineRegistryFile(path string) (*wineRegistry, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parseWineRegistry(raw)
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) (resultErr error) {
	dir := filepath.Dir(path)
	file, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tempPath := file.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tempPath)
		}
	}()
	if _, err := file.Write(data); err != nil {
		return errors.Join(err, file.Close())
	}
	if err := file.Sync(); err != nil {
		return errors.Join(err, file.Close())
	}
	if err := file.Chmod(perm); err != nil {
		return errors.Join(err, file.Close())
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(tempPath, path); err != nil {
		return err
	}
	committed = true
	return nil
}

// SnapshotScreenmanager captures all Screenmanager* DWORD keys for keyPath
// from user.reg without modifying the file.
func SnapshotScreenmanager(userRegPath, keyPath string) (ScreenmanagerSnapshot, error) {
	reg, err := loadWineRegistryFile(userRegPath)
	if err != nil {
		return ScreenmanagerSnapshot{}, fmt.Errorf("read user.reg for snapshot: %w", err)
	}
	normPath := normalizeRegPath(keyPath)
	sec := reg.getSection(normPath, false)
	snap := ScreenmanagerSnapshot{
		KeyPath:        normPath,
		SectionExisted: sec != nil,
		Keys:           make(map[string]uint32),
	}
	if sec != nil {
		for _, k := range sec.order {
			entry := sec.values[k]
			if entry != nil && isManagedDisplayKey(k) && entry.isDword {
				snap.Keys[k] = entry.dword
			}
		}
	}
	return snap, nil
}

// ApplyScreenmanagerWindowed validates the 16:9 resolution and atomically
// writes windowed Screenmanager* and Endfield video_* keys into user.reg while
// preserving exact Unity DJB2 _h* suffixes, Default* keys, and Mac Driver\RetinaMode.
func ApplyScreenmanagerWindowed(userRegPath, keyPath, resolution string) (map[string]string, error) {
	w, h, err := settings.ParseScriptingResolution(resolution)
	if err != nil {
		return nil, err
	}
	reg, err := loadWineRegistryFile(userRegPath)
	if err != nil {
		return nil, fmt.Errorf("read user.reg for scripting resolution: %w", err)
	}
	sec := reg.getSection(keyPath, true)

	fsKey := sec.findScreenmanagerKey(screenmanagerFullscreenPrefix)
	if fsKey == "" {
		fsKey = defaultFullscreenKey
	}
	wKey := sec.findScreenmanagerKey(screenmanagerWidthPrefix)
	if wKey == "" {
		wKey = defaultWidthKey
	}
	hKey := sec.findScreenmanagerKey(screenmanagerHeightPrefix)
	if hKey == "" {
		hKey = defaultHeightKey
	}

	sec.setDword(fsKey, 0)
	sec.setDword(wKey, uint32(w))
	sec.setDword(hKey, uint32(h))

	// Modern Unity FullScreenMode enum: 3 = Windowed (0 is ExclusiveFullScreen).
	if altFS := sec.findScreenmanagerKey(screenmanagerAltFullscreenPrefix); altFS != "" && altFS != fsKey {
		sec.setDword(altFS, unityFullScreenModeWindowed)
	}
	if winW := sec.findScreenmanagerKey(screenmanagerWinWidthPrefix); winW != "" {
		sec.setDword(winW, uint32(w))
	}
	if winH := sec.findScreenmanagerKey(screenmanagerWinHeightPrefix); winH != "" {
		sec.setDword(winH, uint32(h))
	}
	if useNative := sec.findScreenmanagerKey(screenmanagerUseNativePrefix); useNative != "" {
		sec.setDword(useNative, 0)
	}

	// Endfield's own Graphics Manager reads video_full_screen / video_resolution_{width,height}
	// PlayerPrefs DWORDs and overrides Unity CLI flags on startup.
	isEndfield := strings.EqualFold(normalizeRegPath(keyPath), normalizeRegPath(EndfieldRegistryKey))
	if vfs := sec.findScreenmanagerKey(videoFullscreenPrefix); vfs != "" {
		sec.setDword(vfs, 0)
	} else if isEndfield {
		sec.setDword(defaultVideoFullscreenKey, 0)
	}
	if vw := sec.findScreenmanagerKey(videoWidthPrefix); vw != "" {
		sec.setDword(vw, uint32(w))
	} else if isEndfield {
		sec.setDword(defaultVideoWidthKey, uint32(w))
	}
	if vh := sec.findScreenmanagerKey(videoHeightPrefix); vh != "" {
		sec.setDword(vh, uint32(h))
	} else if isEndfield {
		sec.setDword(defaultVideoHeightKey, uint32(h))
	}

	if err := atomicWriteFile(userRegPath, reg.format(), 0o600); err != nil {
		return nil, fmt.Errorf("write user.reg for scripting resolution: %w", err)
	}
	return map[string]string{
		"fullscreen": fsKey,
		"width":      wKey,
		"height":     hKey,
	}, nil
}

// RestoreScreenmanager atomically restores the exact Screenmanager* and video_*
// keys from snap into user.reg without disturbing unrelated registry sections or RetinaMode.
func RestoreScreenmanager(userRegPath string, snap ScreenmanagerSnapshot) error {
	reg, err := loadWineRegistryFile(userRegPath)
	if err != nil {
		return fmt.Errorf("read user.reg for restore: %w", err)
	}
	normPath := normalizeRegPath(snap.KeyPath)
	sec := reg.getSection(normPath, false)

	if !snap.SectionExisted {
		if sec != nil {
			for _, k := range append([]string(nil), sec.order...) {
				if entry := sec.values[k]; entry != nil && isManagedDisplayKey(k) && entry.isDword {
					sec.deleteKey(k)
				}
			}
			if len(sec.values) == 0 && len(sec.metaLines) == 0 && len(sec.trailingComments) == 0 {
				reg.removeSection(normPath)
			}
		}
	} else {
		if sec == nil {
			sec = reg.getSection(normPath, true)
		}
		for _, k := range append([]string(nil), sec.order...) {
			if entry := sec.values[k]; entry != nil && isManagedDisplayKey(k) && entry.isDword {
				sec.deleteKey(k)
			}
		}
		keys := make([]string, 0, len(snap.Keys))
		for k := range snap.Keys {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			sec.setDword(k, snap.Keys[k])
		}
	}

	if err := atomicWriteFile(userRegPath, reg.format(), 0o600); err != nil {
		return fmt.Errorf("write user.reg for restore: %w", err)
	}
	return nil
}

func snapshotDigest(snap ScreenmanagerSnapshot) (string, error) {
	payload, err := json.Marshal(snap)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:]), nil
}

// SaveScreenmanagerSnapshot atomically writes a checksummed snapshot file.
func SaveScreenmanagerSnapshot(path string, snap ScreenmanagerSnapshot) error {
	digest, err := snapshotDigest(snap)
	if err != nil {
		return err
	}
	wrapper := persistedSnapshot{
		Version:  1,
		SHA256:   digest,
		Snapshot: snap,
	}
	data, err := json.MarshalIndent(wrapper, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return atomicWriteFile(path, data, 0o600)
}

// LoadScreenmanagerSnapshot reads and verifies the SHA-256 integrity of a
// persisted snapshot file, rejecting tampered or malformed payloads.
func LoadScreenmanagerSnapshot(path string) (ScreenmanagerSnapshot, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return ScreenmanagerSnapshot{}, err
	}
	var wrapper persistedSnapshot
	if err := json.Unmarshal(data, &wrapper); err != nil {
		return ScreenmanagerSnapshot{}, fmt.Errorf("decode screenmanager snapshot: %w", err)
	}
	if wrapper.Version != 1 || wrapper.SHA256 == "" || wrapper.Snapshot.KeyPath == "" {
		return ScreenmanagerSnapshot{}, errors.New("invalid screenmanager snapshot metadata")
	}
	expected, err := snapshotDigest(wrapper.Snapshot)
	if err != nil {
		return ScreenmanagerSnapshot{}, err
	}
	if !strings.EqualFold(wrapper.SHA256, expected) {
		return ScreenmanagerSnapshot{}, fmt.Errorf("screenmanager snapshot integrity mismatch: expected %s, got %s", expected, wrapper.SHA256)
	}
	return wrapper.Snapshot, nil
}

func snapshotPathForPrefix(prefix string) string {
	return filepath.Join(prefix, screenmanagerSnapshotFilename)
}

// PrepareScriptingScreenmanager verifies the prefix is idle, captures a
// Normal Play snapshot if one is not already pending, and atomically applies
// the validated 16:9 windowed resolution to <prefix>/user.reg.
func PrepareScriptingScreenmanager(prefix, keyPath, resolution string) (string, error) {
	if _, _, err := settings.ParseScriptingResolution(resolution); err != nil {
		return "", err
	}
	if err := wine.CheckPrefixIdle(prefix); err != nil {
		return "", err
	}
	userReg := filepath.Join(prefix, "user.reg")
	snapPath := snapshotPathForPrefix(prefix)

	if _, err := os.Lstat(snapPath); errors.Is(err, os.ErrNotExist) {
		snap, err := SnapshotScreenmanager(userReg, keyPath)
		if err != nil {
			return "", err
		}
		if err := SaveScreenmanagerSnapshot(snapPath, snap); err != nil {
			return "", fmt.Errorf("save screenmanager snapshot: %w", err)
		}
	} else if err != nil {
		return "", err
	} else {
		// Keep the original Normal Play snapshot intact across repeated scripting runs
		// (e.g. if Pinion was closed during a previous scripting session).
		if _, err := LoadScreenmanagerSnapshot(snapPath); err != nil {
			return "", fmt.Errorf("existing screenmanager snapshot is corrupted: %w", err)
		}
	}

	if _, err := ApplyScreenmanagerWindowed(userReg, keyPath, resolution); err != nil {
		return "", err
	}
	return snapPath, nil
}

// RestorePendingScreenmanager restores any saved Normal Play Screenmanager
// snapshot once the prefix is idle and deletes the snapshot file.
func RestorePendingScreenmanager(prefix string) (bool, error) {
	snapPath := snapshotPathForPrefix(prefix)
	if _, err := os.Lstat(snapPath); errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	if err := wine.CheckPrefixIdle(prefix); err != nil {
		return false, err
	}
	snap, err := LoadScreenmanagerSnapshot(snapPath)
	if err != nil {
		return false, err
	}
	userReg := filepath.Join(prefix, "user.reg")
	if err := RestoreScreenmanager(userReg, snap); err != nil {
		return false, err
	}
	if err := os.Remove(snapPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return true, fmt.Errorf("remove restored screenmanager snapshot: %w", err)
	}
	return true, nil
}
