package download

import (
	"archive/zip"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash/crc32"
	"io"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"
	"unicode/utf8"
)

const ownershipFile = ".pinion-installation.json"

// Paths are relative to game/. Never infer membership by walking the
// installation. Each digest comes from a verified manifest or archive.
type installedFiles map[string]verifiedVolume

func (files installedFiles) verify(ctx context.Context, root *os.Root, base string, f File) error {
	name := path.Join(base, "game", f.Path)
	info, err := verifiedFile(ctx, root, name, f.Size, f.MD5)
	if err != nil {
		return err
	}
	if files != nil && singleRegular(info) {
		files[f.Path] = identifyVolume(info, f.MD5)
	}
	return nil
}

// The publisher's external manifest need not list every ZIP member.
func (p *Plan) includeArchiveExtras(ctx context.Context, zr *zip.Reader) error {
	p.Files = p.Files[:len(p.Files):len(p.Files)]
	known := make(map[string]bool, len(p.Files))
	for _, f := range p.Files {
		known[strings.ToLower(f.Path)] = true
	}
	for _, entry := range zr.File {
		name, err := safeName(entry.Name)
		if err != nil {
			return err
		}
		if entry.FileInfo().IsDir() || known[strings.ToLower(name)] {
			continue
		}
		file, err := archiveIdentity(ctx, entry, name)
		if err != nil {
			return err
		}
		p.Files = append(p.Files, file)
	}
	return nil
}

// A failed root switch kept the digest but never published the proof.
// Reconstruct only known supplemental entries. The original digest, not
// this lookup, decides whether the reconstructed proof can be published.
func (p Plan) retryExtras(ctx context.Context, root *os.Root, base string, r *volumeReceipt) error {
	for _, entry := range p.archiveFiles {
		if entry.dir || p.verified[entry.name].MD5 != "" {
			continue
		}
		if r.Differential != "" && entry.name != "game_files" && entry.name != "package_files" {
			continue
		}
		name, err := safeName(entry.name)
		if err != nil {
			return err
		}
		info, digest, err := hashRegular(ctx, root, path.Join(base, "game", name), entry.size)
		if err != nil {
			return err
		}
		if singleRegular(info) {
			p.verified[name] = identifyVolume(info, digest)
		}
	}
	return ctx.Err()
}

func archiveIdentity(ctx context.Context, entry *zip.File, name string) (File, error) {
	in, err := entry.Open()
	if err != nil {
		return File{}, err
	}
	h := md5.New()
	crc := crc32.NewIEEE()
	n, readErr := io.Copy(io.MultiWriter(h, crc), &contextReader{ctx: ctx, r: in})
	if err := errors.Join(readErr, in.Close()); err != nil {
		return File{}, err
	}
	if n != int64(entry.UncompressedSize64) || crc.Sum32() != entry.CRC32 {
		return File{}, ErrStorageChanged
	}
	return File{Path: name, Size: n, MD5: hex.EncodeToString(h.Sum(nil))}, nil
}

type installationProof struct {
	Game              GameID
	Version, Manifest string
	Marker            verifiedVolume
	Directory         uint64
	Files             installedFiles
}

func ownershipDigest(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

func installationIdentity(root *os.Root, r Record) (installationProof, error) {
	var p installationProof
	base := recordBase(r)
	if !validVersion(r.Version) || !validMD5(r.ManifestMD5) ||
		(path.Base(base) != r.Version && path.Base(base) != r.Version+"-"+r.ManifestMD5) ||
		r.Directory != filepath.Join(root.Name(), base, "game") || string(r.Game) != filepath.Base(root.Name()) {
		return p, ErrStorageChanged
	}
	if err := checkDirs(root, path.Join(base, "game")); err != nil {
		return p, err
	}
	marker := path.Join(base, "manifest.md5")
	info, err := root.Lstat(marker)
	if err != nil {
		return p, err
	}
	if !singleRegular(info) || info.Size() != int64(len(r.ManifestMD5)+1) {
		return p, ErrStorageChanged
	}
	data, err := root.ReadFile(marker)
	if err != nil {
		return p, err
	}
	if string(data) != r.ManifestMD5+"\n" {
		return p, ErrStorageChanged
	}
	game, err := root.Lstat(path.Join(base, "game"))
	if err != nil {
		return p, err
	}
	if idOf(game).device != idOf(info).device {
		return p, ErrStorageChanged
	}
	return installationProof{Game: r.Game, Version: r.Version, Manifest: r.ManifestMD5, Marker: identifyVolume(info, sumMD5(data)), Directory: idOf(game).inode}, nil
}

func encodeOwnership(root *os.Root, r Record, files installedFiles) ([]byte, error) {
	p, err := installationIdentity(root, r)
	if err != nil {
		return nil, err
	}
	p.Files = files
	if err := p.validate(); err != nil {
		return nil, err
	}
	data, err := json.Marshal(p)
	if int64(len(data)) > ownershipLimit {
		return nil, ErrStorageChanged
	}
	return data, err
}

// Allow room for inode and change information in addition to the manifest.
const ownershipLimit = 4 * metadataLimit

func (p *installationProof) validate() error {
	if p.Files[storageExecutable(p.Game)].Size <= 0 {
		return ErrStorageChanged
	}
	for rel, v := range p.Files {
		name, err := safeName(rel)
		if err != nil || name != rel || !utf8.ValidString(rel) || v.Device != p.Marker.Device || v.Inode == 0 || v.Size < 0 || !validMD5(v.MD5) {
			return ErrStorageChanged
		}
	}
	return nil
}

func publishOwnership(root *os.Root, r Record, data []byte, digest string) error {
	if ownershipDigest(data) != digest {
		return ErrStorageChanged
	}
	err := publishEvidence(root, recordBase(r), ownershipFile, data)
	if errors.Is(err, os.ErrExist) {
		_, err = readOwnership(root, r, digest)
	}
	return err
}

// Only a matching published proof, never an older CompletedAt or the
// version record by itself, can establish a previous activation.
func readOwnership(root *os.Root, r Record, digest string) (installedFiles, error) {
	expected, err := installationIdentity(root, r)
	if err != nil {
		return nil, err
	}
	name := path.Join(recordBase(r), ownershipFile)
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !singleRegular(info) || info.Size() > ownershipLimit {
		return nil, ErrStorageChanged
	}
	data, err := root.ReadFile(name)
	if err != nil {
		return nil, err
	}
	if digest == "" || ownershipDigest(data) != digest {
		return nil, ErrStorageChanged
	}
	var p installationProof
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, err
	}
	if p.Game != expected.Game || p.Version != expected.Version || p.Manifest != expected.Manifest || p.Directory != expected.Directory || p.Marker != expected.Marker {
		return nil, ErrStorageChanged
	}
	if err := p.validate(); err != nil {
		return nil, err
	}
	return p.Files, nil
}

// The caller has already checked the current root record (or selected
// a version for historical inspection). Only read the matching version.
func loadOwnership(root *os.Root, r Record) (installedFiles, error) {
	if _, err := installationIdentity(root, r); err != nil {
		return nil, err
	}
	r.CleanupWarning = nil
	base := recordBase(r)
	version, err := versionCompleted(root, base, Plan{Game: r.Game, Version: r.Version, ManifestMD5: r.ManifestMD5})
	if err != nil {
		return nil, err
	}
	if version == nil || !reflect.DeepEqual(*version, r) {
		return nil, ErrStorageChanged
	}
	if r.Receipt != nil && r.Receipt.Ownership != "" {
		return readOwnership(root, r, r.Receipt.Ownership)
	}
	name := path.Join(base, legacyReceiptFile)
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !singleRegular(info) || info.Size() > metadataLimit {
		return nil, ErrStorageChanged
	}
	data, err := root.ReadFile(name)
	if err != nil {
		return nil, err
	}
	var saved Record
	if err := json.Unmarshal(data, &saved); err != nil {
		return nil, err
	}
	if saved.Receipt == nil || saved.Receipt.Ownership == "" || saved.Game != r.Game || saved.Version != r.Version || saved.Directory != r.Directory || saved.ManifestMD5 != r.ManifestMD5 {
		return nil, ErrStorageChanged
	}
	return readOwnership(root, r, saved.Receipt.Ownership)
}

func (s *storageCandidate) preserveOwnership(root *os.Root) error {
	// No original inode list survives on old installations. Reject later
	// replacements even when the archive contents happen to match. An
	// earlier timestamp alone never admits a file to this verified set.
	for name, stamp := range s.verified {
		if stamp.Changed > s.record.CompletedAt.UnixNano() {
			delete(s.verified, name)
		}
	}
	data, err := encodeOwnership(root, s.record, s.verified)
	if err != nil {
		return err
	}
	digest := ownershipDigest(data)
	if r := s.record.Receipt; r != nil && r.Ownership != "" {
		return publishOwnership(root, s.record, data, r.Ownership)
	}
	if err := publishOwnership(root, s.record, data, digest); err != nil {
		return err
	}
	s.receipt.Ownership = digest
	return s.saveLegacyReceipt(root)
}
