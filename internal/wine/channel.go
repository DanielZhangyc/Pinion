package wine

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"golang.org/x/mod/semver"
)

const channelLimit = 256 << 10
const channelDomain = "pinion-runtime-channel-v1\n"

var (
	TrustedRuntimeHost       = "dl.xy0v0.top"
	TrustedChannelURL        = "https://" + TrustedRuntimeHost + "/pinion/channel/stable.json"
	TrustedChannelPublicKeys = map[string]ed25519.PublicKey{
		"k1": {
			0x65, 0x0f, 0xe1, 0x71, 0xaa, 0xe7, 0x13, 0x16,
			0x7c, 0x87, 0x4d, 0xa2, 0xde, 0x18, 0xc3, 0x31,
			0x14, 0xa6, 0xa4, 0x3d, 0x22, 0xab, 0x8e, 0x7d,
			0x81, 0x18, 0xf5, 0xa3, 0x73, 0xf7, 0xc7, 0x05,
		},
	}
	ErrChannelDisabled  = errors.New("runtime channel disabled")
	ErrChannelRollback  = errors.New("runtime channel rollback or sequence conflict")
	ErrReleaseWithdrawn = errors.New("runtime release no longer authorized")
	ErrDeltaWithdrawn   = errors.New("runtime delta no longer authorized")
	errInvalidChannel   = errors.New("invalid runtime channel")
)

type channelEnvelope struct {
	Schema    int    `json:"schema"`
	KeyID     string `json:"keyId"`
	Signature string `json:"signature"`
	Payload   string `json:"payload"`
}

type ChannelPayload struct {
	Schema      int              `json:"schema"`
	Channel     string           `json:"channel"`
	Sequence    uint64           `json:"sequence"`
	PublishedAt string           `json:"publishedAt"`
	Releases    []ChannelRelease `json:"releases"`
}

type ChannelRelease struct {
	ID             string         `json:"id"`
	MinAppVersion  string         `json:"minAppVersion"`
	MaxAppVersion  *string        `json:"maxAppVersion"`
	Archive        string         `json:"archive"`
	Size           int64          `json:"size"`
	SHA256         string         `json:"sha256"`
	UnpackedSize   int64          `json:"unpackedSize"`
	ManifestSHA256 string         `json:"manifestSha256"`
	URL            string         `json:"url"`
	Deltas         []ChannelDelta `json:"deltas,omitempty"`
}

type ChannelDelta struct {
	FromID             string `json:"fromId"`
	FromManifestSHA256 string `json:"fromManifestSha256"`
	Size               int64  `json:"size"`
	SHA256             string `json:"sha256"`
	URL                string `json:"url"`
}

func (r ChannelRelease) Descriptor() PackageDescriptor {
	return PackageDescriptor{Schema: 1, ID: r.ID, Archive: r.Archive, Size: r.Size, SHA256: r.SHA256, UnpackedSize: r.UnpackedSize, ManifestSHA256: r.ManifestSHA256, URL: r.URL}
}

func stableVersion(value string) (string, error) {
	v := "v" + strings.TrimPrefix(value, "v")
	if !semver.IsValid(v) || semver.Canonical(v)+semver.Build(v) != v || semver.Prerelease(v) != "" {
		return "", errInvalidChannel
	}
	return semver.Canonical(v), nil
}

func channelURL(raw, path string) bool {
	return TrustedRuntimeHost != "" && (raw == "https://"+TrustedRuntimeHost+path || raw == "https://"+TrustedRuntimeHost+":443"+path)
}

func runtimeObjectURL(raw, id, archive string) bool {
	return channelURL(raw, "/pinion/runtimes/"+id+"/"+archive)
}

func validDigest(s string) bool {
	if len(s) != 64 || s != strings.ToLower(s) {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func (p ChannelPayload) validate() error {
	if p.Schema != 1 || p.Channel != "stable" || p.Sequence == 0 || p.Releases == nil {
		return errInvalidChannel
	}
	if _, err := time.Parse(time.RFC3339, p.PublishedAt); err != nil {
		return errInvalidChannel
	}
	ids := make(map[string]bool)
	for _, r := range p.Releases {
		if ids[r.ID] || r.MaxAppVersion == nil || len(r.Deltas) > 3 || !validDigest(r.SHA256) || !validDigest(r.ManifestSHA256) || !runtimeObjectURL(r.URL, r.ID, r.Archive) {
			return errInvalidChannel
		}
		if err := r.Descriptor().validate(); err != nil {
			return err
		}
		ids[r.ID] = true
		minV, err := stableVersion(r.MinAppVersion)
		if err != nil {
			return err
		}
		if *r.MaxAppVersion != "" {
			maxV, err := stableVersion(*r.MaxAppVersion)
			if err != nil || semver.Compare(maxV, minV) < 0 {
				return errInvalidChannel
			}
		}
		seen := make(map[string]bool)
		for _, d := range r.Deltas {
			name := "delta-from-" + d.FromID + "-" + d.SHA256 + ".tar.gz"
			if seen[d.FromID] || !validRuntimeID(d.FromID) || compareNatural(d.FromID, r.ID) >= 0 || !validDigest(d.FromManifestSHA256) || !validDigest(d.SHA256) || d.Size <= 0 || d.Size >= r.Size || !runtimeObjectURL(d.URL, r.ID, name) {
				return errInvalidChannel
			}
			seen[d.FromID] = true
		}
	}
	return nil
}

func decodeChannelBase64(s string) ([]byte, error) {
	b, err := base64.StdEncoding.Strict().DecodeString(s)
	if err != nil || base64.StdEncoding.EncodeToString(b) != s {
		return nil, errInvalidChannel
	}
	return b, nil
}

func signChannel(p ChannelPayload, keyID string, key ed25519.PrivateKey) ([]byte, error) {
	if len(key) != ed25519.PrivateKeySize || keyID == "" {
		return nil, errInvalidChannel
	}
	if err := p.validate(); err != nil {
		return nil, err
	}
	body, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	sig := ed25519.Sign(key, append([]byte(channelDomain), body...))
	raw, err := json.Marshal(channelEnvelope{Schema: 1, KeyID: keyID, Payload: base64.StdEncoding.EncodeToString(body), Signature: base64.StdEncoding.EncodeToString(sig)})
	if err != nil {
		return nil, err
	}
	if len(raw) > channelLimit {
		return nil, errInvalidChannel
	}
	return raw, nil
}

func verifyChannel(raw []byte) (ChannelPayload, string, error) {
	var env channelEnvelope
	if len(raw) > channelLimit || json.Unmarshal(raw, &env, json.RejectUnknownMembers(true)) != nil || env.Schema != 1 || env.KeyID == "" {
		return ChannelPayload{}, "", errInvalidChannel
	}
	key := TrustedChannelPublicKeys[env.KeyID]
	sig, err := decodeChannelBase64(env.Signature)
	if err != nil || len(key) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize {
		return ChannelPayload{}, "", errInvalidChannel
	}
	body, err := decodeChannelBase64(env.Payload)
	if err != nil || !ed25519.Verify(key, append([]byte(channelDomain), body...), sig) {
		return ChannelPayload{}, "", errInvalidChannel
	}
	var p ChannelPayload
	deltas := json.UnmarshalFunc(func(data []byte, out *[]ChannelDelta) error {
		if data[0] != '[' {
			return errInvalidChannel
		}
		return json.Unmarshal(data, out, json.RejectUnknownMembers(true))
	})
	if err := json.Unmarshal(body, &p, json.RejectUnknownMembers(true), json.WithUnmarshalers(deltas)); err != nil {
		return ChannelPayload{}, "", errInvalidChannel
	}
	if err := p.validate(); err != nil {
		return ChannelPayload{}, "", err
	}
	return p, fmt.Sprintf("%x", sha256.Sum256(body)), nil
}

func (r ChannelRelease) compatible(version string) bool {
	return semver.Compare(version, "v"+strings.TrimPrefix(r.MinAppVersion, "v")) >= 0 && (*r.MaxAppVersion == "" || semver.Compare(version, "v"+strings.TrimPrefix(*r.MaxAppVersion, "v")) <= 0)
}

// ChannelTarget pins the selected full package across pause and resume.
type ChannelTarget struct {
	release ChannelRelease
	version string
}

func (t ChannelTarget) ID() string { return t.release.ID }

func (r ChannelRelease) eligibleTarget(version string, baseline PackageDescriptor) *ChannelTarget {
	cmp := compareNatural(r.ID, baseline.ID)
	if cmp < 0 || cmp == 0 && r.Descriptor() != baseline || !r.compatible(version) {
		return nil
	}
	return &ChannelTarget{release: r, version: version}
}

func (p ChannelPayload) selectTarget(version string, baseline PackageDescriptor) *ChannelTarget {
	var target *ChannelTarget
	for _, r := range p.Releases {
		candidate := r.eligibleTarget(version, baseline)
		if candidate != nil && (target == nil || compareNatural(candidate.ID(), target.ID()) > 0) {
			target = candidate
		}
	}
	return target
}

func (t *ChannelTarget) authorize(p ChannelPayload, d PackageDescriptor, delta *ChannelDelta, version string) error {
	// An embedded baseline may bootstrap before the first signed channel is available.
	if t == nil && p.Sequence == 0 && delta == nil {
		return nil
	}
	for _, r := range p.Releases {
		if r.Descriptor() == d {
			if version == "" && t != nil {
				version = t.version
			}
			v, err := stableVersion(version)
			if err != nil || !r.compatible(v) {
				return ErrRuntimeIncompatible
			}
			if delta != nil && !slices.Contains(r.Deltas, *delta) {
				return ErrDeltaWithdrawn
			}
			return nil
		}
	}
	return ErrReleaseWithdrawn
}
