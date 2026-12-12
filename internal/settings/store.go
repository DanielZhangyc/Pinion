package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"pinion/internal/paths"
)

// Store provides goroutine-safe, schema-versioned persistence for settings.json.
type Store struct {
	path string
	mu   sync.Mutex
	now  func() time.Time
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

func (s *Store) Path() string {
	return s.path
}

func (s *Store) currentTime() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// Load reads and migrates settings in memory without creating directories,
// modifying settings.json, or writing backup files. When settings.json does
// not exist, Load returns Default().
func (s *Store) Load() (Settings, error) {
	res, err := s.LoadResult()
	if err != nil {
		return Settings{}, err
	}
	return res.Settings, nil
}

// LoadResult reads and migrates settings in memory without modifying disk.
func (s *Store) LoadResult() (LoadResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, _, err := s.loadRawLocked()
	return res, err
}

func (s *Store) loadRawLocked() (LoadResult, []byte, error) {
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return LoadResult{
			Settings:  Default(),
			Exists:    false,
			ToVersion: CurrentSchemaVersion,
		}, nil, nil
	}
	if err != nil {
		return LoadResult{}, nil, fmt.Errorf("read settings: %w", err)
	}
	res, err := decodeAndMigrate(data)
	if err != nil {
		return LoadResult{}, data, err
	}
	return res, data, nil
}

// Migrate upgrades an older on-disk settings.json in place after atomically
// syncing a pre-migration backup. Missing files and already-current files are
// left completely untouched.
func (s *Store) Migrate() (LoadResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	res, raw, err := s.loadRawLocked()
	if err != nil {
		return LoadResult{}, err
	}
	if !res.Exists || !res.Migrated {
		return res, nil
	}

	backupPath, err := s.writePreMigrationBackupLocked(raw, res.FromVersion)
	if err != nil {
		return LoadResult{}, fmt.Errorf("backup settings before migration: %w", err)
	}
	if err := s.writeAtomicLocked(res.Settings); err != nil {
		return LoadResult{}, err
	}
	res.BackupPath = backupPath
	return res, nil
}

// Save validates cfg (including Downloads.Directory when non-empty) and
// atomically writes canonical v2 JSON. It refuses to overwrite an on-disk file
// with schema_version > CurrentSchemaVersion, backs up valid older schemas
// before replacing them, and allows overwriting missing or malformed files.
func (s *Store) Save(cfg Settings) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	var (
		needBackup        bool
		backupRaw         []byte
		backupFromVersion int
	)
	raw, err := os.ReadFile(s.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		// Missing file: explicit Save creates it without backup.
	case err != nil:
		return fmt.Errorf("read existing settings: %w", err)
	default:
		res, decodeErr := decodeAndMigrate(raw)
		if errors.Is(decodeErr, ErrUnsupportedVersion) {
			return decodeErr
		}
		if decodeErr == nil && res.FromVersion < CurrentSchemaVersion {
			needBackup = true
			backupRaw = raw
			backupFromVersion = res.FromVersion
		}
	}

	if _, err := cfg.Games.EndfieldGraphics.Resolve(); err != nil {
		return err
	}
	if cfg.Downloads.Directory != "" {
		directory, err := ValidateDirectory(cfg.Downloads.Directory)
		if err != nil {
			return err
		}
		cfg.Downloads.Directory = directory
	}
	if err := normalizeSettings(&cfg); err != nil {
		return err
	}

	if needBackup {
		if _, err := s.writePreMigrationBackupLocked(backupRaw, backupFromVersion); err != nil {
			return fmt.Errorf("backup settings before migration: %w", err)
		}
	}
	return s.writeAtomicLocked(cfg)
}

// Update performs a serialized read-modify-write without validating
// Downloads.Directory against the filesystem so offline disks are preserved.
// Returning ErrNoChange from fn skips writing and skips any backup.
func (s *Store) Update(fn func(*Settings) error) error {
	if fn == nil {
		return errors.New("update settings: nil callback")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	res, raw, err := s.loadRawLocked()
	if err != nil {
		return err
	}
	prefs := res.Settings
	if err := fn(&prefs); err != nil {
		if errors.Is(err, ErrNoChange) {
			return nil
		}
		return err
	}
	if err := normalizeSettings(&prefs); err != nil {
		return err
	}
	if res.Exists && res.Migrated {
		if _, err := s.writePreMigrationBackupLocked(raw, res.FromVersion); err != nil {
			return fmt.Errorf("backup settings before migration: %w", err)
		}
	}
	return s.writeAtomicLocked(prefs)
}

// UpdateOrRecover performs a serialized read-modify-write that recovers from
// non-future-version decode/schema/validation errors (malformed JSON, invalid
// schema_version, or invalid field values) by passing (Default(), loadErr) to
// fn. It ALWAYS aborts immediately without invoking fn or touching disk on
// ErrUnsupportedVersion or on non-os.ErrNotExist file read errors (such as
// EACCES). Returning ErrNoChange from fn skips writing and skips any backup.
func (s *Store) UpdateOrRecover(fn func(prefs *Settings, loadErr error) error) error {
	if fn == nil {
		return errors.New("update settings: nil callback")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	var (
		prefs             Settings
		loadErr           error
		needBackup        bool
		backupRaw         []byte
		backupFromVersion int
	)

	raw, err := os.ReadFile(s.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		prefs = Default()
	case err != nil:
		return fmt.Errorf("read settings: %w", err)
	default:
		res, decodeErr := decodeAndMigrate(raw)
		if errors.Is(decodeErr, ErrUnsupportedVersion) {
			return decodeErr
		}
		if decodeErr != nil {
			prefs = Default()
			loadErr = decodeErr
		} else {
			prefs = res.Settings
			needBackup = res.Exists && res.Migrated
			backupRaw = raw
			backupFromVersion = res.FromVersion
		}
	}

	if err := fn(&prefs, loadErr); err != nil {
		if errors.Is(err, ErrNoChange) {
			return nil
		}
		return err
	}
	if err := normalizeSettings(&prefs); err != nil {
		return err
	}
	if needBackup {
		if _, err := s.writePreMigrationBackupLocked(backupRaw, backupFromVersion); err != nil {
			return fmt.Errorf("backup settings before migration: %w", err)
		}
	}
	return s.writeAtomicLocked(prefs)
}

// UpdateArknightsChannel validates game and persists it while preserving all
// other settings even if the download disk is disconnected.
func (s *Store) UpdateArknightsChannel(game string) error {
	if err := ValidateArknightsChannel(game); err != nil {
		return err
	}
	return s.Update(func(prefs *Settings) error {
		prefs.Games.ArknightsChannel = game
		return nil
	})
}

// UpdateAccentColor validates and normalizes hex and persists it while
// preserving all other settings even if the download disk is disconnected.
func (s *Store) UpdateAccentColor(hex string) error {
	normalized, err := NormalizeAccentColor(hex)
	if err != nil {
		return err
	}
	return s.Update(func(prefs *Settings) error {
		prefs.Appearance.AccentColor = normalized
		return nil
	})
}

func (s *Store) UpdateEndfieldGraphics(g ResolvedEndfieldGraphics) error {
	if err := g.Validate(); err != nil {
		return err
	}
	return s.Update(func(prefs *Settings) error {
		prefs.Games.EndfieldGraphics = g.Persisted()
		return nil
	})
}

// UpdateGame validates and persists per-game launch settings while preserving
// all other settings even if the download disk is disconnected.
func (s *Store) UpdateGame(id string, cfg GameSettings) error {
	return s.Update(func(prefs *Settings) error {
		return prefs.SetGame(id, cfg)
	})
}

func (s *Store) writePreMigrationBackupLocked(raw []byte, fromVersion int) (string, error) {
	dir := filepath.Dir(s.path)
	tmpFile, err := os.CreateTemp(dir, ".settings-backup-*")
	if err != nil {
		return "", fmt.Errorf("create temporary backup: %w", err)
	}
	tmpName := tmpFile.Name()
	defer os.Remove(tmpName)

	if _, err := tmpFile.Write(raw); err != nil {
		return "", errors.Join(fmt.Errorf("write backup: %w", err), tmpFile.Close())
	}
	if err := tmpFile.Chmod(0o600); err != nil {
		return "", errors.Join(fmt.Errorf("chmod backup: %w", err), tmpFile.Close())
	}
	if err := tmpFile.Sync(); err != nil {
		return "", errors.Join(fmt.Errorf("sync backup: %w", err), tmpFile.Close())
	}
	if err := tmpFile.Close(); err != nil {
		return "", fmt.Errorf("close backup: %w", err)
	}

	baseTarget := fmt.Sprintf("%s.v%d.bak", s.path, fromVersion)
	err = linkOrExclusiveWrite(tmpName, baseTarget, raw)
	if err == nil {
		return baseTarget, nil
	}
	if !errors.Is(err, os.ErrExist) {
		return "", fmt.Errorf("commit backup %q: %w", baseTarget, err)
	}

	if info, statErr := os.Lstat(baseTarget); statErr == nil && info.Mode().IsRegular() {
		if existing, readErr := os.ReadFile(baseTarget); readErr == nil && bytes.Equal(existing, raw) {
			return baseTarget, nil
		}
	}

	ts := s.currentTime().Format("20060102-150405")
	for attempt := 0; attempt < 10000; attempt++ {
		var candidate string
		if attempt == 0 {
			candidate = fmt.Sprintf("%s.v%d.%s.bak", s.path, fromVersion, ts)
		} else {
			candidate = fmt.Sprintf("%s.v%d.%s-%d.bak", s.path, fromVersion, ts, attempt)
		}
		err = linkOrExclusiveWrite(tmpName, candidate, raw)
		if err == nil {
			return candidate, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("commit backup %q: %w", candidate, err)
		}
	}
	return "", fmt.Errorf("commit backup: exhausted timestamped filenames for %q", baseTarget)
}

func linkOrExclusiveWrite(tmpName, target string, raw []byte) error {
	err := os.Link(tmpName, target)
	if err == nil {
		return nil
	}
	if !errors.Is(err, syscall.ENOTSUP) && !errors.Is(err, syscall.EOPNOTSUPP) {
		return err
	}
	return writeExclusiveBackup(target, raw)
}

func writeExclusiveBackup(target string, raw []byte) error {
	f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(raw); err != nil {
		closeErr := f.Close()
		removeErr := os.Remove(target)
		return errors.Join(fmt.Errorf("write backup: %w", err), closeErr, removeErr)
	}
	if err := f.Chmod(0o600); err != nil {
		closeErr := f.Close()
		removeErr := os.Remove(target)
		return errors.Join(fmt.Errorf("chmod backup: %w", err), closeErr, removeErr)
	}
	if err := f.Sync(); err != nil {
		closeErr := f.Close()
		removeErr := os.Remove(target)
		return errors.Join(fmt.Errorf("sync backup: %w", err), closeErr, removeErr)
	}
	if err := f.Close(); err != nil {
		removeErr := os.Remove(target)
		return errors.Join(fmt.Errorf("close backup: %w", err), removeErr)
	}
	return nil
}

func (s *Store) writeAtomicLocked(cfg Settings) error {
	if err := normalizeSettings(&cfg); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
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
	if err := file.Chmod(0o600); err != nil {
		return errors.Join(fmt.Errorf("chmod settings: %w", err), file.Close())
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
