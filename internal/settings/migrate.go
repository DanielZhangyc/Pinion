package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// LoadResult describes the outcome of loading or migrating settings.json.
type LoadResult struct {
	Settings      Settings
	Exists        bool
	FromVersion   int
	ToVersion     int
	Migrated      bool
	BackupPath    string
	UnknownFields []string
}

type migrationStep struct {
	from    int
	to      int
	migrate func([]byte) ([]byte, error)
}

var migrations = []migrationStep{
	{from: 0, to: 1, migrate: migrateV0ToV1},
	{from: 1, to: 2, migrate: migrateV1ToV2},
}

func validateMigrationRegistry(steps []migrationStep, minVersion, targetVersion int) error {
	expected := minVersion
	for _, step := range steps {
		if step.from != expected || step.to != expected+1 {
			return fmt.Errorf("non-contiguous migration step v%d -> v%d (expected v%d -> v%d)", step.from, step.to, expected, expected+1)
		}
		if step.migrate == nil {
			return fmt.Errorf("migration step v%d -> v%d has nil handler", step.from, step.to)
		}
		expected = step.to
	}
	if expected != targetVersion {
		return fmt.Errorf("migration registry ends at v%d, want v%d", expected, targetVersion)
	}
	return nil
}

func parseSchemaVersionToken(raw json.RawMessage, maxSupported int) (int, error) {
	token := strings.TrimSpace(string(raw))
	if token == "" {
		return 0, fmt.Errorf("%w: empty value", ErrInvalidSchemaVersion)
	}
	if strings.HasPrefix(token, "-") {
		return 0, fmt.Errorf("%w: %s", ErrInvalidSchemaVersion, token)
	}
	if !isASCIIDigits(token) {
		return 0, fmt.Errorf("%w: %s", ErrInvalidSchemaVersion, token)
	}
	version, err := strconv.Atoi(token)
	if err != nil {
		return 0, fmt.Errorf("%w: %s", ErrInvalidSchemaVersion, token)
	}
	if version < MinSupportedSchemaVersion {
		return 0, fmt.Errorf("%w: %d", ErrInvalidSchemaVersion, version)
	}
	if version > maxSupported {
		return 0, &UnsupportedVersionError{Found: version, Supported: maxSupported}
	}
	return version, nil
}

func detectSchemaVersion(data []byte, maxSupported int) (version int, unknownFields []string, err error) {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(data, &envelope); err != nil {
		return 0, nil, fmt.Errorf("decode settings: %w", err)
	}
	if envelope == nil {
		return 0, nil, errors.New("decode settings: expected a JSON object")
	}

	if rawVersion, ok := envelope["schema_version"]; ok {
		version, err = parseSchemaVersionToken(rawVersion, maxSupported)
		if err != nil {
			return 0, nil, err
		}
	} else {
		version = 0
	}

	if known := knownTopLevelKeys(version); known != nil {
		for k := range envelope {
			if _, ok := known[k]; !ok {
				unknownFields = append(unknownFields, k)
			}
		}
		sort.Strings(unknownFields)
	}
	return version, unknownFields, nil
}

func migrateBytes(data []byte, targetVersion int, steps []migrationStep) (out []byte, fromVersion int, unknownFields []string, err error) {
	fromVersion, unknownFields, err = detectSchemaVersion(data, targetVersion)
	if err != nil {
		return nil, 0, nil, err
	}
	if fromVersion == targetVersion {
		return data, fromVersion, unknownFields, nil
	}

	cur := fromVersion
	current := data
	for cur < targetVersion {
		var matched *migrationStep
		for i := range steps {
			if steps[i].from == cur {
				if matched != nil {
					return nil, fromVersion, unknownFields, fmt.Errorf("duplicate migration step from v%d", cur)
				}
				matched = &steps[i]
			}
		}
		if matched == nil {
			return nil, fromVersion, unknownFields, fmt.Errorf("missing migration step from v%d to v%d", cur, cur+1)
		}
		if matched.to != cur+1 {
			return nil, fromVersion, unknownFields, fmt.Errorf("invalid migration step v%d -> v%d: expected sequential increment", matched.from, matched.to)
		}
		if matched.migrate == nil {
			return nil, fromVersion, unknownFields, fmt.Errorf("nil migration handler for v%d -> v%d", matched.from, matched.to)
		}
		next, err := matched.migrate(current)
		if err != nil {
			return nil, fromVersion, unknownFields, fmt.Errorf("migrate settings v%d -> v%d: %w", matched.from, matched.to, err)
		}
		current = next
		cur = matched.to
	}
	return current, fromVersion, unknownFields, nil
}

func decodeAndMigrate(data []byte) (LoadResult, error) {
	migratedBytes, fromVersion, unknownFields, err := migrateBytes(data, CurrentSchemaVersion, migrations)
	if err != nil {
		return LoadResult{}, err
	}
	var cfg Settings
	if err := json.Unmarshal(migratedBytes, &cfg); err != nil {
		return LoadResult{}, fmt.Errorf("decode settings: %w", err)
	}
	if err := normalizeSettings(&cfg); err != nil {
		return LoadResult{}, fmt.Errorf("validate settings: %w", err)
	}
	return LoadResult{
		Settings:      cfg,
		Exists:        true,
		FromVersion:   fromVersion,
		ToVersion:     CurrentSchemaVersion,
		Migrated:      fromVersion < CurrentSchemaVersion,
		UnknownFields: unknownFields,
	}, nil
}

func migrateV0ToV1(raw []byte) ([]byte, error) {
	var v0 schemaV0
	if err := json.Unmarshal(raw, &v0); err != nil {
		return nil, fmt.Errorf("decode v0 settings: %w", err)
	}

	channel := strings.TrimSpace(v0.ArknightsChannel)
	if err := ValidateArknightsChannel(channel); err != nil {
		channel = ""
	}

	accent, err := NormalizeAccentColor(v0.AccentColor)
	if err != nil {
		return nil, err
	}

	arknights, err := normalizeGameSettings("arknights", GameSettings(v0.Games.Arknights))
	if err != nil {
		return nil, err
	}
	arknightsBilibili, err := normalizeGameSettings("arknights-bilibili", GameSettings(v0.Games.ArknightsBilibili))
	if err != nil {
		return nil, err
	}
	endfield, err := normalizeGameSettings("endfield", GameSettings(v0.Games.Endfield))
	if err != nil {
		return nil, err
	}

	autoDir := strings.TrimSpace(v0.Automation.Dir)
	if autoDir != "" {
		if err := ValidateAutomationDirPath(autoDir); err != nil {
			return nil, err
		}
		autoDir = filepath.Clean(autoDir)
	}

	v1 := schemaV1{
		SchemaVersion:     1,
		DownloadDirectory: v0.DownloadDirectory,
		ArknightsChannel:  channel,
		AccentColor:       accent,
		Games: schemaV1Games{
			Arknights:         schemaV1Game(arknights),
			ArknightsBilibili: schemaV1Game(arknightsBilibili),
			Endfield:          schemaV1Game(endfield),
		},
		Automation: schemaV1Automation{
			Dir:         autoDir,
			AllowedExes: v0.Automation.AllowedExes,
		},
	}
	return json.Marshal(v1)
}

func migrateV1ToV2(raw []byte) ([]byte, error) {
	var v1 schemaV1
	if err := json.Unmarshal(raw, &v1); err != nil {
		return nil, fmt.Errorf("decode v1 settings: %w", err)
	}

	if err := ValidateArknightsChannel(v1.ArknightsChannel); err != nil {
		return nil, err
	}

	accent, err := NormalizeAccentColor(v1.AccentColor)
	if err != nil {
		return nil, err
	}

	arknights, err := normalizeGameSettings("arknights", GameSettings(v1.Games.Arknights))
	if err != nil {
		return nil, err
	}
	arknightsBilibili, err := normalizeGameSettings("arknights-bilibili", GameSettings(v1.Games.ArknightsBilibili))
	if err != nil {
		return nil, err
	}
	endfield, err := normalizeGameSettings("endfield", GameSettings(v1.Games.Endfield))
	if err != nil {
		return nil, err
	}

	autoDir := strings.TrimSpace(v1.Automation.Dir)
	if autoDir != "" {
		if err := ValidateAutomationDirPath(autoDir); err != nil {
			return nil, err
		}
		autoDir = filepath.Clean(autoDir)
	}

	v2 := Settings{
		SchemaVersion: 2,
		Downloads: DownloadsSettings{
			Directory: v1.DownloadDirectory,
		},
		Appearance: AppearanceSettings{
			AccentColor: accent,
		},
		Games: GamesSettings{
			ArknightsChannel:  v1.ArknightsChannel,
			Arknights:         arknights,
			ArknightsBilibili: arknightsBilibili,
			Endfield:          endfield,
		},
		Automation: AutomationSettings{
			Dir: autoDir,
		},
	}
	if err := v2.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(v2)
}
