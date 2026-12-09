package settings

import (
	"errors"
	"fmt"
)

const (
	// MinSupportedSchemaVersion is the oldest settings schema version this
	// build can load and migrate (unversioned or explicit schema_version: 0).
	MinSupportedSchemaVersion = 0
	// CurrentSchemaVersion is the canonical on-disk settings schema version.
	CurrentSchemaVersion = 2
)

var (
	// ErrUnsupportedVersion indicates a settings file whose schema_version is
	// newer than CurrentSchemaVersion and must not be overwritten.
	ErrUnsupportedVersion = errors.New("unsupported settings schema version")
	// ErrInvalidSchemaVersion indicates a malformed, non-integer, negative, or
	// unexpected schema_version value.
	ErrInvalidSchemaVersion = errors.New("invalid settings schema version")
	// ErrNoChange may be returned by Store.Update or Store.UpdateOrRecover
	// callbacks to skip persisting and backing up without reporting an error.
	ErrNoChange = errors.New("settings unchanged")
)

// UnsupportedVersionError reports a settings file written by a newer Pinion
// version than this binary supports.
type UnsupportedVersionError struct {
	Found     int
	Supported int
}

func (e *UnsupportedVersionError) Error() string {
	return fmt.Sprintf("%s: found v%d, supported up to v%d", ErrUnsupportedVersion, e.Found, e.Supported)
}

func (e *UnsupportedVersionError) Unwrap() error {
	return ErrUnsupportedVersion
}

// Frozen wire types for schema v0 (unversioned / schema_version: 0).
// Captures historical v0.1.0-v0.2.1 and 0.3.0-dev flat configs.

type schemaV0Game struct {
	LaunchMode          LaunchMode `json:"launch_mode,omitempty"`
	ScriptingResolution string     `json:"scripting_resolution,omitempty"`
}

type schemaV0Games struct {
	Arknights         schemaV0Game `json:"arknights,omitzero"`
	ArknightsBilibili schemaV0Game `json:"arknights-bilibili,omitzero"`
	Endfield          schemaV0Game `json:"endfield,omitzero"`
}

type schemaV0Automation struct {
	Dir         string `json:"dir,omitempty"`
	AllowedExes string `json:"allowed_exes,omitempty"`
}

type schemaV0 struct {
	SchemaVersion     int                `json:"schema_version,omitempty"`
	DownloadDirectory string             `json:"download_directory,omitempty"`
	ArknightsChannel  string             `json:"arknights_channel,omitempty"`
	AccentColor       string             `json:"accent_color,omitempty"`
	Games             schemaV0Games      `json:"games,omitzero"`
	Automation        schemaV0Automation `json:"automation,omitzero"`
}

// Frozen wire types for schema v1 (schema_version: 1).
// Captures shipped v0.2.x versioned configs and the intermediate output of v0 -> v1.

type schemaV1Game struct {
	LaunchMode          LaunchMode `json:"launch_mode,omitempty"`
	ScriptingResolution string     `json:"scripting_resolution,omitempty"`
}

type schemaV1Games struct {
	Arknights         schemaV1Game `json:"arknights,omitzero"`
	ArknightsBilibili schemaV1Game `json:"arknights-bilibili,omitzero"`
	Endfield          schemaV1Game `json:"endfield,omitzero"`
}

type schemaV1Automation struct {
	Dir         string `json:"dir,omitempty"`
	AllowedExes string `json:"allowed_exes,omitempty"`
}

type schemaV1 struct {
	SchemaVersion     int                `json:"schema_version"`
	DownloadDirectory string             `json:"download_directory,omitempty"`
	ArknightsChannel  string             `json:"arknights_channel,omitempty"`
	AccentColor       string             `json:"accent_color,omitempty"`
	Games             schemaV1Games      `json:"games,omitzero"`
	Automation        schemaV1Automation `json:"automation,omitzero"`
}

// knownTopLevelKeys returns the set of valid top-level JSON keys for a known
// schema version. For unregistered synthetic future versions (used in multi-hop
// migration tests), it returns nil so callers can safely skip unknown-key
// classification without panicking.
func knownTopLevelKeys(version int) map[string]struct{} {
	switch version {
	case 0, 1:
		return map[string]struct{}{
			"schema_version":     {},
			"download_directory": {},
			"arknights_channel":  {},
			"accent_color":       {},
			"games":              {},
			"automation":         {},
		}
	case 2:
		return map[string]struct{}{
			"schema_version": {},
			"downloads":      {},
			"appearance":     {},
			"games":          {},
			"automation":     {},
		}
	default:
		return nil
	}
}
