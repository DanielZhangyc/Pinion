package download

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
)

var (
	// ErrUninstallPending means the installation is not launchable. LoadRecord
	// returns the original Record with this error for an explicitly confirmed retry.
	ErrUninstallPending = errors.New("uninstall incomplete")
	ErrUninstallUnsafe  = errors.New("cannot establish installation ownership")
)

const uninstallFile = ".pinion-uninstall.json"
const retainedFile = ".pinion-retained"

// IDs, not directory timestamps: adding an unrelated file or removing a
// previously verified cache entry must not invalidate the selected game.
type uninstallBinding struct {
	Device                        int64
	Parent, Channel, Marker, Lock uint64
	Active                        struct {
		Inode   uint64
		Version uint64
		Created int64
		Digest  string
	}
}

func bindInstallation(root *os.Root, record Record) (uninstallBinding, error) {
	var b uninstallBinding
	parent, err := os.Lstat(filepath.Dir(root.Name()))
	if err != nil {
		return b, err
	}
	b.Parent, b.Device = idOf(parent).inode, idOf(parent).device
	for name, dest := range map[string]*uint64{".": &b.Channel, ".gryph-download.json": &b.Marker, ".lock": &b.Lock} {
		info, err := root.Lstat(name)
		if err != nil {
			return b, err
		}
		if idOf(info).device != b.Device || name != "." && !singleRegular(info) {
			return b, ErrUninstallUnsafe
		}
		*dest = idOf(info).inode
	}
	active, err := root.Lstat("completed.json")
	if errors.Is(err, os.ErrNotExist) {
		return b, nil
	}
	if err != nil {
		return b, err
	}
	if !singleRegular(active) || idOf(active).device != b.Device || active.Size() > metadataLimit {
		return b, ErrUninstallUnsafe
	}
	data, err := root.ReadFile("completed.json")
	if err != nil {
		return b, err
	}
	b.Active.Inode = idOf(active).inode
	b.Active.Created = active.Sys().(*syscall.Stat_t).Birthtimespec.Nano()
	b.Active.Digest = ownershipDigest(data)
	version, err := root.Lstat(path.Join(recordBase(record), "completed.json"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return b, err
	}
	if err == nil {
		b.Active.Version = idOf(version).inode
	}
	return b, nil
}

// Keep only fixed metadata identities in the recovery record. Game paths
// always come from the digest-bound proof, and caches from the volume receipt.
type uninstallVersion struct {
	Record       Record
	Directory    uint64
	Differential string
	Metadata     map[string]verifiedVolume
	// Preserve the identities of known subdirectories after the ownership
	// proof has been removed. Never use a journal key as a path to open.
	GameDirs map[string]uint64 `json:",omitempty"`
}
type uninstallPlan struct {
	Binding  uninstallBinding
	Versions []uninstallVersion // active first, then previously activated versions
}

func readUninstall(root *os.Root, game GameID) (*uninstallPlan, error) {
	info, err := root.Lstat(uninstallFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !singleRegular(info) || info.Size() > ownershipLimit {
		return nil, errors.Join(ErrUninstallUnsafe, err)
	}
	data, err := root.ReadFile(uninstallFile)
	if err != nil {
		return nil, errors.Join(ErrUninstallUnsafe, err)
	}
	var p uninstallPlan
	if err := json.Unmarshal(data, &p); err != nil || len(p.Versions) == 0 || p.Binding.Active.Inode == 0 {
		return nil, ErrUninstallUnsafe
	}
	for _, v := range p.Versions {
		r := v.Record
		base := recordBase(r)
		if r.Game != game || !validVersion(r.Version) || !validMD5(r.ManifestMD5) || r.CompletedAt.IsZero() ||
			(path.Base(base) != r.Version && path.Base(base) != r.Version+"-"+r.ManifestMD5) ||
			r.Directory != filepath.Join(root.Name(), base, "game") || v.Metadata["completed.json"].Inode == 0 || v.Metadata[ownershipFile].Inode == 0 {
			return nil, ErrUninstallUnsafe
		}
	}
	return &p, nil
}

// Uninstall requires launch.LockForUpdate from the controller. Only a Record
// returned by Install or LoadRecord for this directory can authorize removal.
func (m *Manager) Uninstall(ctx context.Context, confirmed Record) (result error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if confirmed.binding.Active.Inode == 0 {
		return ErrStorageChanged
	}
	c, err := openStorageChannel(m.root, confirmed.Game)
	if err != nil {
		return err
	}
	if c == nil {
		return ErrStorageChanged
	}
	defer func() { result = errors.Join(result, c.close()) }()
	root := c.root
	p, err := readUninstall(root, c.game)
	if err != nil {
		return err
	}
	binding, err := bindInstallation(root, confirmed)
	if err != nil {
		return err
	}
	if binding.Parent != c.parent.inode || p == nil && binding != confirmed.binding ||
		p != nil && (confirmed.binding != p.Binding || !p.matchesRemaining(binding)) {
		return ErrStorageChanged
	}
	confirmed.binding = uninstallBinding{}
	confirmed.CleanupWarning = nil
	if p == nil {
		active, err := loadRecord(root, c.game)
		if err != nil {
			return errors.Join(ErrUninstallUnsafe, err)
		}
		if !reflect.DeepEqual(active, confirmed) {
			return ErrStorageChanged
		}
		p = &uninstallPlan{Binding: binding}
		if err := p.collect(ctx, c, active); err != nil {
			return err
		}
		if err := p.recheck(root, true); err != nil {
			return err
		}
		data, err := json.Marshal(p)
		if err != nil {
			return err
		}
		if int64(len(data)) > ownershipLimit {
			return ErrUninstallUnsafe
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := publishEvidence(root, ".", uninstallFile, data); err != nil {
			return err
		}
	} else if !reflect.DeepEqual(p.Versions[0].Record, confirmed) {
		return ErrStorageChanged
	}
	if err := p.remove(ctx, c, binding.Active.Inode != 0); err != nil {
		return errors.Join(ErrUninstallPending, err)
	}
	return nil
}

// A pointer may be gone at restart. Check the surviving bindings here and
// each version record separately in remove, including when the root is gone.
func (p *uninstallPlan) matchesRemaining(now uninstallBinding) bool {
	expected := p.Binding
	if now.Active.Inode == 0 {
		expected.Active = uninstallBinding{}.Active
	} else if now.Active.Version == 0 {
		expected.Active.Version = 0
	}
	return now == expected
}

func (p *uninstallPlan) recheck(root *os.Root, hasRoot bool) error {
	if err := realAncestors(root.Name()); err != nil {
		return errors.Join(ErrStorageChanged, err)
	}
	current, err := os.Lstat(root.Name())
	if err != nil || !current.IsDir() || idOf(current).inode != p.Binding.Channel || idOf(current).device != p.Binding.Device {
		return errors.Join(ErrStorageChanged, err)
	}
	now, err := bindInstallation(root, p.Versions[0].Record)
	if err != nil || (now.Active.Inode != 0) != hasRoot || !p.matchesRemaining(now) {
		return errors.Join(ErrStorageChanged, err)
	}
	return nil
}

func (p *uninstallPlan) collect(ctx context.Context, c *storageChannel, active Record) error {
	root := c.root
	// A pre-upgrade active installation may still have its original archive.
	// Establish the same proof as cache cleanup, without deleting the archive.
	files, err := loadOwnership(root, active)
	if errors.Is(err, os.ErrNotExist) {
		if err := recoverUninstallProof(ctx, c, active); err != nil {
			return errors.Join(ErrUninstallUnsafe, err)
		}
		files, err = loadOwnership(root, active)
	}
	if err != nil {
		return errors.Join(ErrUninstallUnsafe, err)
	}
	if err := p.addVersion(ctx, root, active, files); err != nil {
		return errors.Join(ErrUninstallUnsafe, err)
	}
	return visitActivated(ctx, c, active, func(old Record, files installedFiles) error {
		if files == nil {
			// An interrupted first maintenance pass left evidence of
			// activation only. Require the original archive proof as well.
			if err := recoverUninstallProof(ctx, c, old); err != nil {
				if ctx.Err() == nil && isHistoricalUnproven(err) {
					return nil
				}
				return err
			}
			var err error
			files, err = loadOwnership(root, old)
			if err != nil {
				if ctx.Err() == nil && isHistoricalUnproven(err) {
					return nil
				}
				return err
			}
		}
		if err := p.addVersion(ctx, root, old, files); err != nil {
			if ctx.Err() == nil && isHistoricalUnproven(err) {
				return nil
			}
			return err
		}
		return nil
	})
}

func isHistoricalUnproven(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrStorageChanged) ||
		errors.Is(err, ErrChecksum) || errors.Is(err, ErrUninstallUnsafe)
}

func visitActivated(ctx context.Context, c *storageChannel, active Record, visit func(Record, installedFiles) error) error {
	root := c.root
	entries, err := readStorageDir(root, "versions")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		base := path.Join("versions", entry.Name())
		if !entry.IsDir() || base == recordBase(active) {
			continue
		}
		version, suffix, qualified := strings.Cut(entry.Name(), "-")
		if !validVersion(version) || qualified && !validMD5(suffix) {
			continue
		}
		name := path.Join(base, "completed.json")
		info, err := root.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !singleRegular(info) || info.Size() > metadataLimit || idOf(info).device != c.parent.device {
			continue
		}
		data, err := root.ReadFile(name)
		if err != nil {
			return err
		}
		var old previousInstallation
		if json.Unmarshal(data, &old) != nil || old.Game != c.game || old.Version != version || recordBase(old.Record) != base {
			continue
		}
		// A version commit can survive a failed root switch. Only a
		// published proof or a prior root binding establishes activation.
		files, err := loadOwnership(root, old.Record)
		if errors.Is(err, os.ErrNotExist) && old.Activation != "" {
			digest, checkErr := activationDigest(root, old.Record)
			if checkErr == nil && digest == old.Activation {
				err = nil
			}
		}
		if err != nil {
			if errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrStorageChanged) {
				continue
			}
			return err
		}
		if err := visit(old.Record, files); err != nil {
			return err
		}
	}
	return nil
}

func recoverUninstallProof(ctx context.Context, c *storageChannel, r Record) error {
	source, err := versionStorage(ctx, c, r)
	if err != nil {
		return err
	}
	if source != nil {
		return source.prepareCleanup(ctx, c)
	}
	// Older differential installs can retain the authenticated target
	// manifest after all volumes are gone. Without the patch receipt the
	// same path may be debris from a failed patch followed by a full install.
	source = &storageCandidate{record: r, cutoff: r.installationCutoff(), files: make(map[string]verifiedVolume), verified: make(installedFiles)}
	receipt, err := source.loadReceipt(c.root)
	if err != nil {
		return err
	}
	if receipt == nil || receipt.Differential == "" || receipt.Ownership != "" {
		return ErrUninstallUnsafe
	}
	source.receipt = volumeReceipt{Differential: receipt.Differential, Volumes: slices.Clone(receipt.Volumes)}
	target := path.Join(recordBase(r), "target-game_files")
	if err := source.remember(c.root, target); err != nil {
		return err
	}
	if stamp := source.files[target]; stamp.Size > metadataLimit || stamp.Changed > source.cutoff {
		return ErrUninstallUnsafe
	}
	if err := source.checkLegacyPatch(ctx, c.root, nil); err != nil {
		return err
	}
	return source.preserveOwnership(c.root)
}

func (p *uninstallPlan) addVersion(ctx context.Context, root *os.Root, r Record, files installedFiles) error {
	base := recordBase(r)
	exe := storageExecutable(r.Game)
	stamp, ok := files[exe]
	if !ok || stamp.Device != p.Binding.Device {
		return ErrUninstallUnsafe
	}
	if _, err := matchedFile(ctx, root, path.Join(base, "game", exe), stamp); err != nil {
		return err
	}
	info, err := root.Lstat(base)
	if err != nil || idOf(info).device != p.Binding.Device {
		return errors.Join(ErrUninstallUnsafe, err)
	}
	v := uninstallVersion{Record: r, Directory: idOf(info).inode, Metadata: make(map[string]verifiedVolume), GameDirs: make(map[string]uint64)}
	names := []string{"completed.json", ownershipFile, "manifest.md5"}
	cutoff := r.installationCutoff()
	receipt := r.Receipt
	if receipt == nil || receipt.Ownership == "" {
		names = append(names, legacyReceiptFile)
		data, err := root.ReadFile(path.Join(base, legacyReceiptFile))
		if err != nil {
			return err
		}
		var saved Record
		if err := json.Unmarshal(data, &saved); err != nil {
			return err
		}
		receipt = saved.Receipt
		if receipt == nil || saved.CompletedAt.IsZero() || saved.CompletedAt.After(r.CompletedAt) {
			return ErrUninstallUnsafe
		}
		cutoff = min(cutoff, saved.installationCutoff())
		if receipt.Ownership == "" {
			names = append(names, legacyReceiptFile+".sha256")
		}
	}
	if receipt.Differential != "" {
		if !validMD5(receipt.Differential) || volumeGroupID(receipt.Volumes) != receipt.Differential {
			return ErrUninstallUnsafe
		}
		v.Differential = receipt.Differential
		names = append(names, "target-game_files")
	}
	// Inspect every known parent before journaling or removing the first
	// member. A redirected subtree must not strand a partial installation.
	for dir := range uninstallDirs(receipt.Differential, files) {
		if err := ctx.Err(); err != nil {
			return err
		}
		full := path.Join(base, dir)
		if err := checkDirs(root, full); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return errors.Join(ErrUninstallUnsafe, err)
		}
		info, err := root.Lstat(full)
		if err != nil || idOf(info).device != p.Binding.Device {
			return errors.Join(ErrUninstallUnsafe, err)
		}
		if strings.HasPrefix(dir, "game/") {
			v.GameDirs[dir] = idOf(info).inode
		}
	}
	for _, name := range names {
		full := path.Join(base, name)
		info, err := root.Lstat(full)
		if err != nil || !singleRegular(info) || idOf(info).device != p.Binding.Device || info.Size() > ownershipLimit {
			return errors.Join(ErrUninstallUnsafe, err)
		}
		opened, digest, err := hashRegular(ctx, root, full, info.Size())
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return errors.Join(ErrStorageChanged, err)
		}
		if !os.SameFile(opened, info) {
			return ErrStorageChanged
		}
		if name == "target-game_files" && (digest != r.ManifestMD5 || identifyVolume(opened, "").Changed > cutoff) {
			return ErrUninstallUnsafe
		}
		v.Metadata[name] = identifyVolume(opened, digest)
	}
	p.Versions = append(p.Versions, v)
	return nil
}

// Ctime can change on an immutable-flag toggle. Require the original
// file, size and contents even after such a change.
func matchedFile(ctx context.Context, root *os.Root, name string, stamp verifiedVolume) (os.FileInfo, error) {
	if err := checkDirs(root, path.Dir(name)); err != nil {
		return nil, err
	}
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !singleRegular(info) || idOf(info) != (fileID{stamp.Device, stamp.Inode}) || info.Size() != stamp.Size ||
		info.Sys().(*syscall.Stat_t).Birthtimespec.Nano() > stamp.Changed {
		return nil, ErrStorageChanged
	}
	checked, err := verifiedFile(ctx, root, name, stamp.Size, stamp.MD5)
	if err != nil {
		return nil, err
	}
	if !singleRegular(checked) || identifyVolume(checked, "") != identifyVolume(info, "") {
		return nil, ErrStorageChanged
	}
	return checked, nil
}

func removeMember(root *os.Root, name string, info os.FileInfo) error {
	dir, err := root.OpenRoot(path.Dir(name))
	if err != nil {
		return err
	}
	defer dir.Close()
	return removeCheckedVolume(dir, path.Base(name), info)
}

func (p *uninstallPlan) remove(ctx context.Context, c *storageChannel, hasRoot bool) error {
	root := c.root
	journal, err := root.Lstat(uninstallFile)
	if err != nil || !singleRegular(journal) {
		return errors.Join(ErrStorageChanged, err)
	}
	active, err := root.Lstat("completed.json")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if (err == nil) != hasRoot {
		return ErrStorageChanged
	}
	for _, v := range p.Versions {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := p.recheck(root, hasRoot); err != nil {
			return err
		}
		if err := v.remove(ctx, c, journal, hasRoot); err != nil {
			return err
		}
		if err := v.reserveReinstall(ctx, root, p.Versions[0].Record); err != nil {
			return err
		}
	}
	if err := p.recheck(root, hasRoot); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if hasRoot {
		if err := removeCheckedVolume(root, "completed.json", active); err != nil {
			return err
		}
	}
	return removeCheckedVolume(root, uninstallFile, journal)
}

// If the hot update's qualified directory holds personal files, the cleared
// original slot is the only other valid location for the same release. Keep
// game/ and a valid manifest marker for the existing Endfield mapping. Never
// repurpose a pending version or a directory outside this uninstall plan.
func (v uninstallVersion) reserveReinstall(ctx context.Context, root *os.Root, current Record) error {
	base := recordBase(v.Record)
	if base != path.Join("versions", current.Version) || base == recordBase(current) {
		return nil
	}
	if _, err := root.Lstat(path.Join(recordBase(current), retainedFile)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if _, err := root.Lstat(path.Join(base, retainedFile)); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	marker := path.Join(base, "manifest.md5")
	target := []byte(current.ManifestMD5 + "\n")
	if _, err := matchedFile(ctx, root, marker, v.Metadata["manifest.md5"]); err != nil {
		// Only the exact published result counts as a completed switch.
		// A different marker must survive, and recovery must stay pending.
		if !errors.Is(err, ErrStorageChanged) && !errors.Is(err, ErrChecksum) {
			return err
		}
		info, statErr := root.Lstat(marker)
		if statErr != nil || !singleRegular(info) || idOf(info).device != v.Metadata["manifest.md5"].Device || info.Size() != int64(len(target)) {
			return errors.Join(ErrStorageChanged, statErr)
		}
		if err := verifyFile(ctx, root, marker, info.Size(), sumMD5(target)); err != nil {
			return errors.Join(ErrStorageChanged, err)
		}
		return nil
	}
	// The old fixed .tmp may belong to another writer or an interrupted
	// attempt. Publish from a fresh exclusive sibling, leaving it untouched.
	tmp, err := writeMetadataTemp(root, marker, target)
	if err != nil {
		return err
	}
	if err := root.Rename(tmp, marker); err != nil {
		return errors.Join(err, root.Remove(tmp))
	}
	return nil
}

func (v uninstallVersion) remove(ctx context.Context, c *storageChannel, journal os.FileInfo, hasRoot bool) error {
	root := c.root
	base := recordBase(v.Record)
	if err := checkDirs(root, base); err != nil {
		return err
	}
	info, err := root.Lstat(base)
	if err != nil || idOf(info).inode != v.Directory || idOf(info).device != c.parent.device {
		return errors.Join(ErrStorageChanged, err)
	}
	_, err = matchedFile(ctx, root, path.Join(base, "completed.json"), v.Metadata["completed.json"])
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil && hasRoot {
		files, err := loadOwnership(root, v.Record)
		if err != nil {
			return err
		}
		// Finish verified downloads while the executable is still present.
		source, err := versionStorage(ctx, c, v.Record)
		if err != nil {
			return err
		}
		if source != nil {
			if _, err := source.clean(ctx, c); err != nil {
				return err
			}
		}
		names := make([]string, 0, len(files))
		for rel := range files {
			names = append(names, rel)
		}
		slices.Sort(names)
		missing := make(map[string]map[fileID]string)
		for _, rel := range names {
			if err := ctx.Err(); err != nil {
				return err
			}
			name := path.Join(base, "game", rel)
			info, err := matchedFile(ctx, root, name, files[rel])
			if errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrStorageChanged) || errors.Is(err, ErrChecksum) {
				dir := path.Dir(name)
				if missing[dir] == nil {
					missing[dir] = make(map[fileID]string)
				}
				stamp := files[rel]
				missing[dir][fileID{stamp.Device, stamp.Inode}] = rel
				continue
			}
			if err != nil {
				return err
			}
			if err := removeMember(root, name, info); err != nil {
				return err
			}
		}
		// A previous removal can stop after the private rename. Look only
		// beside the original member, even if a new file occupies its name.
		for dir, ids := range missing {
			if err := checkDirs(root, dir); err != nil {
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				return err
			}
			err := visitIsolated(ctx, root, dir, func(full string, parent, entry os.FileInfo) error {
				rel, ok := ids[idOf(entry)]
				if !ok || idOf(parent).device != c.parent.device {
					return nil
				}
				// A private directory predating this uninstall cannot have
				// been created by its interrupted removal.
				if parent.Sys().(*syscall.Stat_t).Birthtimespec.Nano() < journal.Sys().(*syscall.Stat_t).Birthtimespec.Nano() {
					return nil
				}
				info, err := matchedFile(ctx, root, full, files[rel])
				if errors.Is(err, ErrStorageChanged) || errors.Is(err, ErrChecksum) {
					return nil
				}
				if err != nil {
					return err
				}
				local, err := root.OpenRoot(dir)
				if err != nil {
					return err
				}
				defer local.Close()
				return finishIsolatedVolume(local, path.Base(rel), strings.TrimPrefix(full, dir+"/"), info)
			})
			if err != nil {
				return err
			}
		}
	}
	// With either pointer missing, retire only the journal-bound metadata.
	// Protect all surviving payload before allowing a fresh installation.
	if err := v.protectRemaining(ctx, root, journal); err != nil {
		return err
	}
	for _, name := range []string{"completed.json", ownershipFile, legacyReceiptFile, legacyReceiptFile + ".sha256", "target-game_files"} {
		stamp, ok := v.Metadata[name]
		if !ok {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		full := path.Join(base, name)
		info, err := matchedFile(ctx, root, full, stamp)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if err := removeMember(root, full, info); err != nil {
			return err
		}
	}
	return nil
}

func uninstallDirs(differential string, files installedFiles) map[string]bool {
	dirs := map[string]bool{"game": true, "cache": true, "staging": true, "patch-staging": true}
	if validMD5(differential) {
		dirs["differential-"+differential+"/cache"] = true
	}
	for name := range files {
		for d := path.Dir(path.Join("game", name)); !dirs[d]; d = path.Dir(d) {
			dirs[d] = true
		}
	}
	return dirs
}

// Keep game/ and manifest.md5 for the existing Endfield mapping. A later
// install must not reuse any retained data as an archive or extraction target.
// Inspect only directories implied by the verified installation, never descend
// into user-created directories.
func (v uninstallVersion) protectRemaining(ctx context.Context, root *os.Root, journal os.FileInfo) error {
	base := recordBase(v.Record)
	var dirs []string
	for dir := range uninstallDirs(v.Differential, nil) {
		dirs = append(dirs, dir)
	}
	for len(dirs) > 0 {
		dir := dirs[0]
		dirs = dirs[1:]
		if err := ctx.Err(); err != nil {
			return err
		}
		full := path.Join(base, dir)
		if err := checkDirs(root, full); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		entries, err := readStorageDir(root, full)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			child := path.Join(dir, entry.Name())
			if entry.IsDir() {
				info, err := entry.Info()
				if err != nil {
					return err
				}
				if idOf(info) == (fileID{v.Metadata[ownershipFile].Device, v.GameDirs[child]}) {
					dirs = append(dirs, child)
					continue
				}
				// Recovery may have removed the isolated file just before
				// exiting. Ignore only an empty private directory of this run.
				token, ok := strings.CutPrefix(entry.Name(), cleanupPrefix)
				if ok && cleanupToken(token) && info.Mode().Perm() == 0700 && idOf(info).device == v.Metadata[ownershipFile].Device &&
					info.Sys().(*syscall.Stat_t).Birthtimespec.Nano() >= journal.Sys().(*syscall.Stat_t).Birthtimespec.Nano() {
					children, err := readStorageDir(root, path.Join(base, child))
					if err != nil {
						return err
					}
					if len(children) == 0 {
						continue
					}
				}
			}
			return markRetained(root, base)
		}
	}
	return nil
}

func markRetained(root *os.Root, base string) error {
	err := publishEvidence(root, base, retainedFile, nil)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	return err
}
