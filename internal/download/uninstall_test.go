package download

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path"
	"syscall"
	"testing"
)

func TestUninstallChannel(t *testing.T) {
	for _, game := range []GameID{Arknights, ArknightsBilibili, Endfield} {
		t.Run(string(game), func(t *testing.T) {
			m := storageManager(t)
			root := installationRoot(t, m, game)
			p, base := localPlan(t, root, game, "1.0")
			r, err := m.Install(t.Context(), p, nil)
			requireOK(t, err)
			other := ArknightsBilibili
			if game == other {
				other = Arknights
			}
			otherRoot := installationRoot(t, m, other)
			q, otherBase := localPlan(t, otherRoot, other, "1.0")
			_, err = m.Install(t.Context(), q, nil)
			requireOK(t, err)
			requireOK(t, root.WriteFile(path.Join(base, "game/save.dat"), []byte("mine"), 0600))
			requireOK(t, root.WriteFile(path.Join(base, "game/config.ini"), []byte("personal"), 0600))
			requireOK(t, root.WriteFile(packName(base, 1)+".part", []byte("resume"), 0600))
			requireOK(t, New(m.root).Uninstall(t.Context(), r))
			for _, name := range []string{"completed.json", path.Join(base, "completed.json"), path.Join(base, ownershipFile), path.Join(base, "game", fixtureExecutable(game))} {
				requireGone(t, root, name)
			}
			if _, err := m.LoadRecord(game); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("still installed: %v", err)
			}
			requireBytes(t, root, path.Join(base, "game/save.dat"), "mine")
			requireBytes(t, root, path.Join(base, "game/config.ini"), "personal")
			requireBytes(t, root, packName(base, 1)+".part", "resume")
			requireProof(t, otherRoot, otherBase, fixtureExecutable(other))
		})
	}
}

func TestUninstallReinstall(t *testing.T) {
	for _, mode := range []string{"config", "volume", "unknown", "hardlink", "link"} {
		t.Run(mode, func(t *testing.T) {
			m := storageManager(t)
			root, base := retainedInstall(t, m, Endfield, false)
			r, err := m.LoadRecord(Endfield)
			requireOK(t, err)
			// Build the same full package elsewhere, so the fixture cannot
			// silently truncate a protected file in the installation.
			source := installationRoot(t, storageManager(t), Endfield)
			p, src := localPlan(t, source, Endfield, r.Version)
			name := path.Join(base, "game/config.ini")
			switch mode {
			case "config":
				requireOK(t, root.WriteFile(name, []byte("personal"), 0600))
			case "volume":
				name = packName(base, 0)
				data, err := root.ReadFile(name)
				requireOK(t, err)
				requireOK(t, root.WriteFile("foreign", data, 0600))
				requireOK(t, root.Rename("foreign", name))
			case "unknown":
				name = path.Join(base, "game/user.save")
				requireOK(t, root.WriteFile(name, []byte("save"), 0600))
			case "hardlink":
				requireOK(t, root.Link(name, "personal"))
			case "link":
				requireOK(t, root.Rename(name, "personal"))
				requireOK(t, root.Symlink("../../../personal", name))
			}
			before, err := root.Lstat(name)
			requireOK(t, err)
			data, err := root.ReadFile(name)
			requireOK(t, err)
			check := func() {
				t.Helper()
				now, err := root.Lstat(name)
				requireOK(t, err)
				if !os.SameFile(before, now) {
					t.Fatal("retained item replaced")
				}
				requireBytes(t, root, name, string(data))
			}
			requireOK(t, m.Uninstall(t.Context(), r))
			check()
			requireGone(t, root, packName(base, 1))
			next, err := prepareVersion(root, p)
			requireOK(t, err)
			requireOK(t, makeDirs(root, path.Join(next, "cache")))
			for i := range p.Packs {
				part, err := source.ReadFile(packName(src, i))
				requireOK(t, err)
				out, err := root.OpenFile(packName(next, i), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
				requireOK(t, err)
				_, err = out.Write(part)
				requireOK(t, errors.Join(err, out.Close()))
			}
			installed, err := New(m.root).Install(t.Context(), p, nil)
			requireOK(t, err)
			requireOK(t, installed.CleanupWarning)
			check()
			requireProof(t, root, next, "Endfield.exe", "config.ini")
			if err := m.Uninstall(t.Context(), r); !errors.Is(err, ErrStorageChanged) {
				t.Fatalf("stale confirmation: %v", err)
			}
			requireOK(t, New(m.root).Uninstall(t.Context(), installed))
			check()
			requireGone(t, root, path.Join(next, "game/Endfield.exe"))
		})
	}
}

func TestUninstallRetainedVolumes(t *testing.T) {
	for _, kind := range []string{"locked", "cache-link", "root", "version"} {
		t.Run(kind, func(t *testing.T) {
			m := storageManager(t)
			root, base := retainedInstall(t, m, ArknightsBilibili, false)
			r, err := m.LoadRecord(ArknightsBilibili)
			requireOK(t, err)
			switch kind {
			case "locked":
				release := protectPack(t, root, packName(base, 1))
				err = New(m.root).Uninstall(t.Context(), r)
				release()
				if !errors.Is(err, ErrUninstallPending) || !errors.Is(err, syscall.EPERM) {
					t.Fatalf("interruption: %v", err)
				}
				requireGone(t, root, packName(base, 0))
				requireBytes(t, root, path.Join(base, "game/Arknights.exe"), "arknights-bilibili 1.0")
				next, err := New(m.root).LoadRecord(ArknightsBilibili)
				if !errors.Is(err, ErrUninstallPending) {
					t.Fatal(err)
				}
				requireOK(t, New(m.root).Uninstall(t.Context(), next))
				requireGone(t, root, packName(base, 1))
				return
			case "cache-link":
				requireOK(t, root.Rename(path.Join(base, "cache"), path.Join(base, "other")))
				requireOK(t, root.Symlink("other", path.Join(base, "cache")))
			case "root":
				requireOK(t, os.Rename(m.root, m.root+".previous"))
				requireOK(t, os.Mkdir(m.root, 0700))
				requireOK(t, os.Rename(path.Join(m.root+".previous", string(r.Game)), path.Join(m.root, string(r.Game))))
			case "version":
				name := path.Join(base, "completed.json")
				requireOK(t, root.Rename(name, "previous"))
				requireOK(t, root.WriteFile(name, []byte("{}"), 0600))
			}
			err = New(m.root).Uninstall(t.Context(), r)
			if err == nil || errors.Is(err, ErrUninstallPending) {
				t.Fatalf("unsafe preflight: %v", err)
			}
			requireGone(t, root, uninstallFile)
			requireBytes(t, root, path.Join(base, "game/Arknights.exe"), "arknights-bilibili 1.0")
			for i, stamp := range r.Receipt.Volumes {
				name := packName(base, i)
				if kind == "cache-link" {
					name = path.Join(base, "other", path.Base(name))
				}
				requireOK(t, verifyFile(t.Context(), root, name, stamp.Size, stamp.MD5))
			}
		})
	}
}

func TestUninstallRejected(t *testing.T) {
	for _, kind := range []string{"lock", "cancel", "wrong-channel", "stale", "record", "version-record", "marker", "directory", "executable", "symlink", "hardlink", "unproven"} {
		t.Run(kind, func(t *testing.T) {
			m := storageManager(t)
			root := installationRoot(t, m, Endfield)
			p, base := localPlan(t, root, Endfield, "1.0")
			r, err := m.Install(t.Context(), p, nil)
			requireOK(t, err)
			exe := path.Join(base, "game/Endfield.exe")
			ctx := t.Context()
			want := ErrUninstallUnsafe
			switch kind {
			case "lock":
				lock, err := root.Open(".lock")
				requireOK(t, err)
				defer lock.Close()
				requireOK(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
				want = ErrStorageBusy
			case "cancel":
				c, cancel := context.WithCancel(ctx)
				cancel()
				ctx = c
				want = context.Canceled
			case "wrong-channel":
				r.Game = Arknights
				want = ErrStorageChanged
			case "stale":
				q, _ := localPlan(t, root, Endfield, "2.0")
				_, err = m.Install(ctx, q, nil)
				requireOK(t, err)
				want = ErrStorageChanged
			case "record", "version-record", "marker", "executable":
				name := map[string]string{"record": "completed.json", "version-record": path.Join(base, "completed.json"), "marker": ".gryph-download.json", "executable": exe}[kind]
				data, err := root.ReadFile(name)
				requireOK(t, err)
				requireOK(t, root.WriteFile("replacement", data, 0600))
				requireOK(t, root.Rename("replacement", name))
				if kind != "executable" {
					want = ErrStorageChanged
				}
			case "directory":
				requireOK(t, root.Rename(path.Join(base, "game"), "other"))
				requireOK(t, root.Symlink("../../other", path.Join(base, "game")))
				exe = "other/Endfield.exe"
			case "symlink":
				requireOK(t, root.Rename(exe, "original"))
				requireOK(t, root.Symlink("../../../original", exe))
				exe = "original"
			case "hardlink":
				requireOK(t, root.Link(exe, "another"))
			case "unproven":
				legacyRecords(t, root, r)
				requireOK(t, root.Remove(path.Join(base, ownershipFile)))
				r, err = m.LoadRecord(Endfield)
				requireOK(t, err)
			}
			err = New(m.root).Uninstall(ctx, r)
			if !errors.Is(err, want) || errors.Is(err, ErrUninstallPending) {
				t.Fatalf("expected %v, got %v", want, err)
			}
			requireBytes(t, root, exe, "endfield 1.0")
			_, err = root.Lstat("completed.json")
			requireOK(t, err)
		})
	}
}

type cancelUninstall struct {
	context.Context
	cancel  context.CancelFunc
	root    *os.Root
	removed string
}

func (c cancelUninstall) Err() error {
	if _, err := c.root.Lstat(c.removed); errors.Is(err, os.ErrNotExist) {
		c.cancel()
	}
	return c.Context.Err()
}

func TestUninstallInterrupted(t *testing.T) {
	for _, kind := range []string{"pause", "blocked", "root-blocked", "metadata-blocked", "new-record", "new-version"} {
		t.Run(kind, func(t *testing.T) {
			m := storageManager(t)
			root := installationRoot(t, m, Arknights)
			p, base := localPlan(t, root, Arknights, "1.0")
			r, err := m.Install(t.Context(), p, nil)
			requireOK(t, err)
			exe := path.Join(base, "game/Arknights.exe")
			if kind == "blocked" || kind == "root-blocked" || kind == "metadata-blocked" {
				target := map[string]string{"blocked": exe, "root-blocked": "completed.json", "metadata-blocked": path.Join(base, ownershipFile)}[kind]
				release := protectPack(t, root, target)
				r, err = m.LoadRecord(Arknights)
				requireOK(t, err)
				err = m.Uninstall(t.Context(), r)
				release()
				if !errors.Is(err, syscall.EPERM) {
					t.Fatalf("expected protected file: %v", err)
				}
			} else {
				ctx, cancel := context.WithCancel(t.Context())
				err = m.Uninstall(cancelUninstall{ctx, cancel, root, exe}, r)
				cancel()
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				requireGone(t, root, exe)
			}
			if !errors.Is(err, ErrUninstallPending) {
				t.Fatalf("no retry: %v", err)
			}
			next := New(m.root)
			pending, err := next.LoadRecord(Arknights)
			if !errors.Is(err, ErrUninstallPending) || pending.ManifestMD5 != r.ManifestMD5 {
				t.Fatalf("partial reported launchable: %+v %v", pending, err)
			}
			if _, err := next.Install(t.Context(), p, nil); !errors.Is(err, ErrUninstallPending) {
				t.Fatalf("installed over recovery: %v", err)
			}
			if kind == "new-record" || kind == "new-version" {
				name := "completed.json"
				if kind == "new-version" {
					name = path.Join(base, name)
				}
				data, err := root.ReadFile(name)
				requireOK(t, err)
				requireOK(t, root.WriteFile("other", data, 0600))
				requireOK(t, root.Rename("other", name))
				if err := next.Uninstall(t.Context(), pending); !errors.Is(err, ErrStorageChanged) {
					t.Fatalf("new installation touched: %v", err)
				}
				requireBytes(t, root, name, string(data))
				requireBytes(t, root, path.Join(base, "game/config.ini"), "settings")
				return
			}
			requireOK(t, next.Uninstall(t.Context(), pending))
			requireGone(t, root, exe)
			requireGone(t, root, "completed.json")
			if _, err := next.LoadRecord(Arknights); !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
		})
	}
}

func TestUninstallHistory(t *testing.T) {
	m := storageManager(t)
	root := installationRoot(t, m, Arknights)
	a, first := localPlan(t, root, Arknights, "1.0")
	_, err := m.Install(t.Context(), a, nil)
	requireOK(t, err)
	same := func(version string) (Plan, string) {
		p, source := localPlan(t, root, Arknights, version)
		p.Version = a.Version
		dest, err := prepareVersion(root, p)
		requireOK(t, err)
		requireOK(t, root.Rename(path.Join(source, "cache"), path.Join(dest, "cache")))
		return p, dest
	}
	b, pending := same("1.1")
	requireOK(t, root.Mkdir("completed.json.tmp", 0700))
	if _, err := m.Install(t.Context(), b, nil); err == nil {
		t.Fatal("expected root failure")
	}
	requireOK(t, root.Remove("completed.json.tmp"))
	c, active := same("1.2")
	r, err := m.Install(t.Context(), c, nil)
	requireOK(t, err)
	requireOK(t, New(m.root).Uninstall(t.Context(), r))
	for _, base := range []string{first, active} {
		requireGone(t, root, path.Join(base, "game/Arknights.exe"))
		requireGone(t, root, path.Join(base, "completed.json"))
	}
	requireBytes(t, root, path.Join(pending, "game/Arknights.exe"), "arknights 1.1")
	for i, pack := range b.Packs {
		requireOK(t, verifyFile(t.Context(), root, packName(pending, i), pack.Size, pack.MD5))
	}
	_, err = New(m.root).Install(t.Context(), b, nil)
	requireOK(t, err)
	requireProof(t, root, pending, "Arknights.exe")
}

func TestUninstallLegacy(t *testing.T) {
	for _, kind := range []string{"full", "patch", "full-cleaned", "patch-cleaned"} {
		t.Run(kind, func(t *testing.T) {
			m := storageManager(t)
			var root *os.Root
			var base, cache string
			game := Arknights
			if kind == "patch" || kind == "patch-cleaned" {
				game = Endfield
				root, base, cache = retainedPatch(t, m, false)
				requireOK(t, root.Remove("versions/1.0/"+ownershipFile))
				data, err := root.ReadFile("versions/1.0/completed.json")
				requireOK(t, err)
				var old Record
				requireOK(t, json.Unmarshal(data, &old))
				legacyRecordsOnly, err := json.Marshal(Record{Game: old.Game, Version: old.Version, Directory: old.Directory, ManifestMD5: old.ManifestMD5, CompletedAt: old.CompletedAt})
				requireOK(t, err)
				requireOK(t, atomicWrite(root, "versions/1.0/completed.json", legacyRecordsOnly))
			} else {
				root, base = retainedInstall(t, m, game, true)
				cache = base
			}
			requireOK(t, root.Remove(path.Join(base, ownershipFile)))
			if kind == "full-cleaned" || kind == "patch-cleaned" {
				result := scanTestStorage(t, m).CleanChannel(t.Context(), game)
				if result.Err != nil || result.Removed != 2 {
					t.Fatal(result)
				}
			}
			r, err := New(m.root).LoadRecord(game)
			requireOK(t, err)
			requireOK(t, New(m.root).Uninstall(t.Context(), r))
			requireGone(t, root, path.Join(base, "game", fixtureExecutable(game)))
			requireGone(t, root, path.Join(base, "completed.json"))
			requireGone(t, root, path.Join(base, ownershipFile))
			for i := range 2 {
				requireGone(t, root, packName(cache, i))
			}
			if game == Endfield {
				requireBytes(t, root, "versions/1.0/game/Endfield.exe", "endfield 1.0")
				requireGone(t, root, path.Join(base, "target-game_files"))
			}
		})
	}
}

func TestUninstallPatchTarget(t *testing.T) {
	for _, mode := range []string{"receipt", "changed", "full-source"} {
		t.Run(mode, func(t *testing.T) {
			m := storageManager(t)
			root := installationRoot(t, m, Endfield)
			p, _ := localPlan(t, root, Endfield, "1.0")
			old, err := m.Install(t.Context(), p, nil)
			requireOK(t, err)
			pp := &patchPlan{oldVersion: old.Version, oldManifest: old.ManifestMD5}
			patch, base := splitPlan(t, root, Endfield, "2.0", pp, true)
			cache := patchCacheBase(base, pp)
			for _, dir := range []string{"game", "patch-staging"} {
				requireOK(t, makeDirs(root, path.Join(base, dir)))
			}
			lock, err := root.Open(".lock")
			requireOK(t, err)
			defer lock.Close()
			requireOK(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
			receipt := &volumeReceipt{Differential: pp.identity, Volumes: make([]verifiedVolume, len(patch.Packs))}
			for i, pack := range patch.Packs {
				requireOK(t, m.fetchVolume(t.Context(), root, pack, packName(cache, i), &receipt.Volumes[i], nil))
			}
			r, err := applyPatch(t.Context(), root, patch, base, old, receipt, func(string, string, int64, int64) {})
			requireOK(t, err)
			requireOK(t, lock.Close())
			for i := range patch.Packs {
				requireGone(t, root, packName(cache, i))
			}
			// Old differential receipt, without installation proof or archive.
			requireOK(t, root.Remove(path.Join(base, ownershipFile)))
			r.Receipt.Ownership = ""
			if mode == "full-source" {
				r.Receipt.Differential = ""
			}
			data, err := json.Marshal(r)
			requireOK(t, err)
			requireOK(t, atomicWrite(root, path.Join(base, "completed.json"), data))
			requireOK(t, atomicWrite(root, "completed.json", data))
			target := path.Join(base, "target-game_files")
			if mode == "changed" {
				requireOK(t, root.WriteFile(target, []byte("unknown"), 0600))
			}
			r, err = New(m.root).LoadRecord(Endfield)
			requireOK(t, err)
			err = New(m.root).Uninstall(t.Context(), r)
			exe := path.Join(base, "game/Endfield.exe")
			if mode != "receipt" {
				if !errors.Is(err, ErrUninstallUnsafe) {
					t.Fatal(err)
				}
				requireBytes(t, root, exe, "endfield 2.0")
				requireBytes(t, root, "completed.json", string(data))
				return
			}
			requireOK(t, err)
			requireGone(t, root, exe)
			requireGone(t, root, target)
			requireBytes(t, root, path.Join(base, "game/game_files"), "")
			requireGone(t, root, "versions/1.0/game/Endfield.exe")
		})
	}
}
