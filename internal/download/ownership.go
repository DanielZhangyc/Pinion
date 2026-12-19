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
	"slices"
	"strings"
	"unicode/utf8"
)

const ownershipFile = ".pinion-installation.json"

// Published paths are relative to game/. The transient write set uses
// root-relative destinations and no digest until the final verification.
type installedFiles map[string]verifiedVolume

func (r Record) installationCutoff() int64 {
	if r.InstalledNS != 0 {
		return min(r.InstalledNS, r.CompletedAt.UnixNano())
	}
	return r.CompletedAt.UnixNano()
}

// Keep the staging inode through publication. A matching digest at a later
// path lookup is not evidence that this installation produced the file.
func (written installedFiles) publish(root *os.Root, f *os.File, tmp, dest string) error {
	if written == nil {
		if err := f.Close(); err != nil {
			return err
		}
		return root.Rename(tmp, dest)
	}
	info, err := f.Stat()
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return written.rename(root, info, tmp, dest)
}

func (written installedFiles) rename(root *os.Root, src os.FileInfo, tmp, dest string) error {
	current, err := root.Lstat(tmp)
	if err != nil {
		return err
	}
	if !singleRegular(current) || identifyVolume(current, "") != identifyVolume(src, "") {
		return ErrStorageChanged
	}
	if err := root.Rename(tmp, dest); err != nil {
		return err
	}
	// Rename may change ctime. Take the final stamp before progress callbacks.
	info, err := root.Lstat(dest)
	if err != nil {
		return err
	}
	if !singleRegular(info) || !os.SameFile(src, info) {
		return ErrStorageChanged
	}
	written[dest] = identifyVolume(info, "")
	return nil
}

// A pause or failed patch may leave valid outputs for a later full install.
// Save only writes from this attempt. These are never activation evidence.
const interruptedPrefix = ".pinion-written-"

func (written installedFiles) saveInterrupted(root *os.Root, base string, result *error) {
	if *result == nil || len(written) == 0 {
		return
	}
	data, err := json.Marshal(written)
	if err == nil {
		err = publishEvidence(root, base, interruptedPrefix+ownershipDigest(data), data)
	}
	if err != nil {
		*result = errors.Join(*result, err)
	}
}

// Checkpoints can corroborate an already verified member, never supply a
// path to open. A copied or changed file must not inherit its old stamp.
func (written installedFiles) resume(root *os.Root, base string, verified installedFiles, aliases map[string]string, exe string) error {
	entries, err := readStorageDir(root, base)
	if err != nil {
		return err
	}
	var previousProgram bool
	for _, entry := range entries {
		digest, ok := strings.CutPrefix(entry.Name(), interruptedPrefix)
		if !ok || len(digest) != 2*sha256.Size {
			continue
		}
		name := path.Join(base, entry.Name())
		info, err := root.Lstat(name)
		if err != nil {
			return err
		}
		if !singleRegular(info) || info.Size() > ownershipLimit {
			continue
		}
		data, err := root.ReadFile(name)
		if err != nil {
			return err
		}
		if ownershipDigest(data) != digest {
			continue
		}
		var previous installedFiles
		if err := json.Unmarshal(data, &previous); err != nil {
			return err
		}
		for dest, stamp := range previous {
			rel, ok := strings.CutPrefix(dest, base+"/game/")
			if alias, found := aliases[rel]; found {
				rel = alias
			}
			v, known := verified[rel]
			v.MD5 = ""
			if ok && known && v == stamp {
				written[path.Join(base, "game", rel)] = stamp
			} else if ok && rel == exe {
				previousProgram = true
			}
		}
	}
	// A failed patch may already have published its program. On retry a
	// replacement must not pass as a preexisting, unowned manifest match.
	if previousProgram && written[path.Join(base, "game", exe)].Inode == 0 {
		return ErrStorageChanged
	}
	return nil
}

func (r *volumeReceipt) excludeUnwritten(root *os.Root, base string, written, verified installedFiles, exe string) error {
	for name, rel := range r.Aliases {
		if original, ok := written[path.Join(base, "game", name)]; ok {
			written[path.Join(base, "game", rel)] = original
		}
	}
	var err error
	for rel := range verified {
		if _, ok := written[path.Join(base, "game", rel)]; !ok {
			err = written.resume(root, base, verified, r.Aliases, exe)
			break
		}
	}
	for rel, v := range verified {
		v.MD5 = ""
		if written[path.Join(base, "game", rel)] != v {
			r.Excluded = append(r.Excluded, rel)
		}
	}
	// An unowned member stays excluded under both verified spellings,
	// including when rebuilding the proof from the archive alone.
	for name, rel := range r.Aliases {
		if slices.Contains(r.Excluded, rel) {
			r.Excluded = append(r.Excluded, name)
		}
	}
	slices.Sort(r.Excluded)
	return err
}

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

func sameMember(root *os.Root, base, rel string, stamp verifiedVolume) (bool, error) {
	full := path.Join(base, "game", rel)
	if err := regular(root, full); err != nil {
		return false, err
	}
	info, err := root.Lstat(full)
	if err != nil {
		return false, err
	}
	return singleRegular(info) && identifyVolume(info, stamp.MD5) == stamp, nil
}

// Check spelling differences after extraction. A case-folded match is
// only a hint; separate files still need separate verification.
func (p *Plan) includeArchiveExtras(ctx context.Context, root *os.Root, base string, zr *zip.Reader, r *volumeReceipt) error {
	p.Files = p.Files[:len(p.Files):len(p.Files)]
	known := make(map[string]string, len(p.Files))
	for _, f := range p.Files {
		known[strings.ToLower(f.Path)] = f.Path
	}
	for _, entry := range zr.File {
		name, err := safeName(entry.Name)
		if err != nil {
			return err
		}
		rel := known[strings.ToLower(name)]
		if entry.FileInfo().IsDir() || rel == name {
			continue
		}
		if rel != "" {
			info, err := root.Lstat(path.Join(base, "game", name))
			if err != nil {
				return err
			}
			same, err := sameMember(root, base, rel, identifyVolume(info, ""))
			if err != nil {
				return err
			}
			if same {
				if r.Aliases == nil {
					r.Aliases = make(map[string]string)
				}
				r.Aliases[name] = rel
				continue
			}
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
	if r.Receipt != nil {
		for name, rel := range r.Receipt.Aliases {
			v, ok := p.Files[name]
			if !ok {
				continue
			}
			// Rebuilding from the ZIP must prove that its spelling still
			// resolves to the manifest member, even on case-sensitive media.
			if clean, err := safeName(rel); err != nil || clean != rel || strings.ToLower(name) != strings.ToLower(rel) {
				return nil, ErrStorageChanged
			}
			same, err := sameMember(root, recordBase(r), rel, v)
			if err != nil {
				return nil, err
			}
			if !same {
				return nil, ErrStorageChanged
			}
			delete(p.Files, name)
			p.Files[rel] = v
		}
		for _, rel := range r.Receipt.Excluded {
			delete(p.Files, rel)
		}
	}
	// The launcher always opens the channel's canonical executable name.
	// A differently spelled manifest key must identify that exact file.
	exe := storageExecutable(r.Game)
	if _, ok := p.Files[exe]; !ok && (r.Receipt == nil || !slices.Contains(r.Receipt.Excluded, exe)) {
		for rel, v := range p.Files {
			if !strings.EqualFold(rel, exe) {
				continue
			}
			same, err := sameMember(root, recordBase(r), exe, v)
			if err != nil {
				return nil, err
			}
			if !same {
				return nil, ErrStorageChanged
			}
			delete(p.Files, rel)
			p.Files[exe] = v
			break
		}
	}
	if err := p.validate(r); err != nil {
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

func (p *installationProof) validate(r Record) error {
	exe := storageExecutable(p.Game)
	if p.Files[exe].Size <= 0 && (r.Receipt == nil || !slices.Contains(r.Receipt.Excluded, exe)) {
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
	if err := p.validate(r); err != nil {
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
	r.binding = uninstallBinding{}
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
	if saved.Receipt == nil || saved.Game != r.Game || saved.Version != r.Version || saved.Directory != r.Directory || saved.ManifestMD5 != r.ManifestMD5 {
		return nil, ErrStorageChanged
	}
	if saved.Receipt.Ownership == "" {
		// A pre-upgrade cleanup may have published its immutable receipt
		// already. Bind the new digest to that exact receipt without replacing it.
		anchor := path.Join(base, legacyReceiptFile+".sha256")
		info, err := root.Lstat(anchor)
		if err != nil {
			return nil, err
		}
		if !singleRegular(info) || info.Size() != 4*sha256.Size {
			return nil, ErrStorageChanged
		}
		link, err := root.ReadFile(anchor)
		if err != nil {
			return nil, err
		}
		digest, ok := strings.CutPrefix(string(link), ownershipDigest(data))
		if !ok {
			return nil, ErrStorageChanged
		}
		return readOwnership(root, r, digest)
	}
	return readOwnership(root, r, saved.Receipt.Ownership)
}

func (s *storageCandidate) preserveOwnership(root *os.Root) error {
	// No original inode list survives on old installations. Reject later
	// replacements even when the archive contents happen to match. An
	// earlier timestamp alone never admits a file to this verified set.
	for name, stamp := range s.verified {
		if stamp.Changed > s.cutoff {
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
	base := recordBase(s.record)
	if stamp, ok := s.files[path.Join(base, legacyReceiptFile)]; ok {
		name := path.Join(base, legacyReceiptFile)
		info, err := root.Lstat(name)
		if err != nil || !singleRegular(info) || identifyVolume(info, "") != stamp {
			return errors.Join(ErrStorageChanged, err)
		}
		saved, err := root.ReadFile(name)
		if err != nil {
			return err
		}
		return publishEvidence(root, base, legacyReceiptFile+".sha256", []byte(ownershipDigest(saved)+digest))
	}
	s.receipt.Ownership = digest
	return s.saveLegacyReceipt(root)
}
