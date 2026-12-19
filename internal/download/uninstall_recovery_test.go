package download

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path"
	"testing"
)

// Prepare the archive outside the destination. In particular, the fixture
// must never overwrite a retained volume when installing the same release.
func stageUninstallPlan(t *testing.T, root *os.Root, version, contents string) (Plan, string) {
	t.Helper()
	src := installationRoot(t, storageManager(t), Arknights)
	p, source := localPlan(t, src, Arknights, contents)
	p.Version = version
	dest, err := prepareVersion(root, p)
	requireOK(t, err)
	requireOK(t, makeDirs(root, path.Join(dest, "cache")))
	for i := range p.Packs {
		requireOK(t, os.Link(path.Join(src.Name(), packName(source, i)), path.Join(root.Name(), packName(dest, i))))
		requireOK(t, src.Remove(packName(source, i)))
	}
	return p, dest
}

func TestUninstallMissingPointer(t *testing.T) {
	for _, kind := range []string{"version", "root", "both", "root-version-replaced"} {
		t.Run(kind, func(t *testing.T) { testMissingPointer(t, kind) })
	}
}

func testMissingPointer(t *testing.T, kind string) {
	t.Helper()
	m := storageManager(t)
	root := installationRoot(t, m, Arknights)
	p, base := localPlan(t, root, Arknights, "1.0")
	r, err := m.Install(t.Context(), p, nil)
	requireOK(t, err)
	config := path.Join(base, "game/config.ini")
	requireOK(t, root.WriteFile(config, []byte("personal"), 0600))
	exe := path.Join(base, "game/Arknights.exe")
	ctx, cancel := context.WithCancel(t.Context())
	err = m.Uninstall(cancelUninstall{ctx, cancel, root, exe}, r)
	cancel()
	if !errors.Is(err, context.Canceled) || !errors.Is(err, ErrUninstallPending) {
		t.Fatal(err)
	}
	requireGone(t, root, exe)
	version := path.Join(base, "completed.json")
	pointer := version
	if kind != "version" {
		pointer = "completed.json"
	}
	requireOK(t, root.Rename(pointer, "saved"))
	if kind == "both" {
		requireOK(t, root.Rename(version, "saved-version"))
	}
	if kind == "root-version-replaced" {
		data, err := root.ReadFile(version)
		requireOK(t, err)
		requireOK(t, root.Rename(version, "saved-version"))
		requireOK(t, root.WriteFile(version, data, 0600))
	}
	next := New(m.root)
	pending, err := next.LoadRecord(Arknights)
	if !errors.Is(err, ErrUninstallPending) {
		t.Fatal(err)
	}
	if kind == "root-version-replaced" {
		if err := next.Uninstall(t.Context(), pending); !errors.Is(err, ErrStorageChanged) {
			t.Fatalf("version replacement accepted: %v", err)
		}
		requireBytes(t, root, config, "personal")
		requireOK(t, root.Rename(version, "replacement"))
		requireOK(t, root.Rename("saved-version", version))
	}
	requireOK(t, next.Uninstall(t.Context(), pending))
	requireGone(t, root, version)
	requireGone(t, root, uninstallFile)
	requireBytes(t, root, config, "personal")
	_, err = root.Lstat("saved")
	requireOK(t, err)
	p, _ = stageUninstallPlan(t, root, "1.0", "1.0")
	fresh, err := next.Install(t.Context(), p, nil)
	requireOK(t, err)
	requireOK(t, fresh.CleanupWarning)
	requireBytes(t, root, config, "personal")
	requireOK(t, next.Uninstall(t.Context(), fresh))
	requireBytes(t, root, config, "personal")
}

func installNested(t *testing.T, m *Manager, root *os.Root, game GameID, member string) (Record, string) {
	t.Helper()
	var buf, manifest bytes.Buffer
	w := zip.NewWriter(&buf)
	p := Plan{Game: game, Version: "1.0"}
	for _, name := range []string{fixtureExecutable(game), member} {
		out, err := w.Create(name)
		requireOK(t, err)
		_, err = out.Write([]byte(name))
		requireOK(t, err)
		f := File{Path: name, Size: int64(len(name)), MD5: sumMD5([]byte(name))}
		requireOK(t, json.NewEncoder(&manifest).Encode(f))
		p.Files = append(p.Files, f)
	}
	requireOK(t, w.Close())
	p.ManifestMD5, p.ManifestBytes = sumMD5(manifest.Bytes()), int64(manifest.Len())
	p.DownloadBytes = int64(buf.Len())
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), p.DownloadBytes)
	requireOK(t, err)
	p.archiveFiles, p.UnpackedBytes, err = inspectPatchArchive(zr)
	requireOK(t, err)
	p.Packs = []Pack{{URL: "https://launcher.hypergryph.com/", Size: p.DownloadBytes, MD5: sumMD5(buf.Bytes())}}
	base, err := prepareVersion(root, p)
	requireOK(t, err)
	requireOK(t, makeDirs(root, path.Join(base, "cache")))
	requireOK(t, root.WriteFile(packName(base, 0), buf.Bytes(), 0600))
	r, err := m.Install(t.Context(), p, nil)
	requireOK(t, err)
	requireOK(t, r.CleanupWarning)
	return r, base
}

func TestUninstallNestedLink(t *testing.T) {
	m := storageManager(t)
	root := installationRoot(t, m, Endfield)
	const member = "Endfield_Data/StreamingAssets/VFS/replaced.chk"
	r, base := installNested(t, m, root, Endfield, member)
	game := path.Join(base, "game")
	dir := path.Join(game, "Endfield_Data")
	requireOK(t, root.Rename(dir, dir+".saved"))
	requireOK(t, root.Symlink("Endfield_Data.saved", dir))
	err := m.Uninstall(t.Context(), r)
	if !errors.Is(err, ErrUninstallUnsafe) || errors.Is(err, ErrUninstallPending) {
		t.Errorf("nested link passed preflight: %v", err)
	}
	requireGone(t, root, uninstallFile)
	requireBytes(t, root, path.Join(game, "Endfield.exe"), "Endfield.exe")
	requireBytes(t, root, path.Join(game, member), member)
	requireOK(t, root.Remove(dir))
	requireOK(t, root.Rename(dir+".saved", dir))
	current, err := New(m.root).LoadRecord(Endfield)
	requireOK(t, err)
	requireOK(t, m.Uninstall(t.Context(), current))
	requireGone(t, root, path.Join(game, member))
}

func TestUninstallSameVersion(t *testing.T) {
	for _, kind := range []string{"retained", "root-retry", "missing-old", "both-retained", "nested-root-retry", "nested-save", "isolated-retry", "isolated-save", "manifest-retry", "marker-replaced"} {
		t.Run(kind, func(t *testing.T) {
			m := storageManager(t)
			root := installationRoot(t, m, Arknights)
			var old string
			if kind == "nested-root-retry" || kind == "nested-save" {
				_, old = installNested(t, m, root, Arknights, "Arknights_Data/StreamingAssets/VFS/replaced.chk")
			} else {
				a, base := localPlan(t, root, Arknights, "1.0")
				_, err := m.Install(t.Context(), a, nil)
				requireOK(t, err)
				old = base
			}
			b, pending := stageUninstallPlan(t, root, "1.0", "1.1")
			requireOK(t, root.Mkdir("completed.json.tmp", 0700))
			if _, err := m.Install(t.Context(), b, nil); err == nil {
				t.Fatal("expected root failure")
			}
			requireOK(t, root.Remove("completed.json.tmp"))
			c, active := stageUninstallPlan(t, root, "1.0", "1.2")
			r, err := m.Install(t.Context(), c, nil)
			requireOK(t, err)
			config := path.Join(active, "game/config.ini")
			if kind == "missing-old" {
				requireOK(t, root.Rename(path.Join(old, "game/Arknights.exe"), "saved"))
			} else {
				requireOK(t, root.WriteFile(config, []byte("personal"), 0600))
			}
			var save string
			if kind == "both-retained" {
				save = path.Join(old, "game/save.dat")
				requireOK(t, root.WriteFile(save, []byte("save"), 0600))
			}
			marker := path.Join(old, "manifest.md5")
			tmp := marker + ".tmp"
			if kind != "retained" && kind != "missing-old" && kind != "both-retained" {
				target := "completed.json"
				switch kind {
				case "isolated-retry", "isolated-save":
					target = path.Join(old, "game/Arknights.exe")
				case "manifest-retry", "marker-replaced":
					target = path.Join(old, ownershipFile)
				}
				release := protectPack(t, root, target)
				err = m.Uninstall(t.Context(), r)
				release()
				if !errors.Is(err, ErrUninstallPending) {
					t.Fatal(err)
				}
				if kind == "isolated-retry" || kind == "isolated-save" {
					dir := path.Join(path.Dir(target), cleanupPrefix+rand.Text())
					requireOK(t, root.Mkdir(dir, 0700))
					requireOK(t, root.Rename(target, path.Join(dir, rand.Text())))
					if kind == "isolated-save" {
						save = path.Join(dir, "save.dat")
					}
				} else {
					requireGone(t, root, path.Join(old, "completed.json"))
				}
				if kind == "nested-save" {
					save = path.Join(old, "game/Arknights_Data/StreamingAssets/VFS/save.dat")
				}
				if save != "" {
					requireOK(t, root.WriteFile(save, []byte("save"), 0600))
				}
				if kind == "manifest-retry" {
					requireOK(t, root.WriteFile(tmp, []byte("do not overwrite"), 0600))
				}
				requireGone(t, root, path.Join(active, "completed.json"))
				r, err = New(m.root).LoadRecord(Arknights)
				if !errors.Is(err, ErrUninstallPending) {
					t.Fatal(err)
				}
			}
			if kind == "marker-replaced" {
				requireOK(t, root.Rename(marker, "original"))
				requireOK(t, root.WriteFile(marker, []byte("unrelated"), 0600))
				err = New(m.root).Uninstall(t.Context(), r)
				if !errors.Is(err, ErrStorageChanged) || !errors.Is(err, ErrUninstallPending) {
					t.Fatalf("accepted a foreign marker: %v", err)
				}
				requireBytes(t, root, marker, "unrelated")
				requireOK(t, root.Rename(marker, "foreign"))
				requireOK(t, root.Rename("original", marker))
			}
			requireOK(t, New(m.root).Uninstall(t.Context(), r))
			requireGone(t, root, path.Join(active, "game/Arknights.exe"))
			requireGone(t, root, "completed.json")
			if kind == "missing-old" {
				requireBytes(t, root, "saved", "arknights 1.0")
				requireBytes(t, root, path.Join(old, "game/config.ini"), "settings")
			} else {
				requireBytes(t, root, config, "personal")
				if save != "" {
					if _, err := prepareVersion(root, c); !errors.Is(err, ErrUninstallUnsafe) {
						t.Fatalf("unsafe slot reuse: %v", err)
					}
					requireBytes(t, root, save, "save")
				} else {
					fresh, dest := stageUninstallPlan(t, root, "1.0", "1.2")
					if dest != old {
						t.Fatalf("expected the cleared directory, got %s", dest)
					}
					r, err := New(m.root).Install(t.Context(), fresh, nil)
					requireOK(t, err)
					requireOK(t, r.CleanupWarning)
					requireProof(t, root, dest, "Arknights.exe", "config.ini")
					requireOK(t, New(m.root).Uninstall(t.Context(), r))
					requireBytes(t, root, config, "personal")
					if kind == "manifest-retry" {
						requireBytes(t, root, tmp, "do not overwrite")
					}
				}
			}
			requireBytes(t, root, path.Join(pending, "game/Arknights.exe"), "arknights 1.1")
			for i, pack := range b.Packs {
				requireOK(t, verifyFile(t.Context(), root, packName(pending, i), pack.Size, pack.MD5))
			}
			_, err = New(m.root).Install(t.Context(), b, nil)
			requireOK(t, err)
			requireProof(t, root, pending, "Arknights.exe")
		})
	}
}

func TestUninstallIsolatedWithoutJournal(t *testing.T) {
	m := storageManager(t)
	root := installationRoot(t, m, Arknights)
	p, base := localPlan(t, root, Arknights, "1.0")
	r, err := m.Install(t.Context(), p, nil)
	requireOK(t, err)
	name := path.Join(base, "game/config.ini")
	dir := path.Join(path.Dir(name), cleanupPrefix+rand.Text())
	requireOK(t, root.Mkdir(dir, 0700))
	isolated := path.Join(dir, rand.Text())
	requireOK(t, root.Rename(name, isolated))
	requireOK(t, m.Uninstall(t.Context(), r))
	requireBytes(t, root, isolated, "settings")
}

func TestUninstallIsolated(t *testing.T) {
	for _, kind := range []string{"original", "conflict", "copy", "changed", "hardlink", "linked-dir", "unrelated-dir"} {
		t.Run(kind, func(t *testing.T) {
			m := storageManager(t)
			root := installationRoot(t, m, Arknights)
			p, base := localPlan(t, root, Arknights, "1.0")
			r, err := m.Install(t.Context(), p, nil)
			requireOK(t, err)
			exe := path.Join(base, "game/Arknights.exe")
			release := protectPack(t, root, exe)
			err = m.Uninstall(t.Context(), r)
			release()
			if !errors.Is(err, ErrUninstallPending) {
				t.Fatal(err)
			}
			dir := path.Join(path.Dir(exe), cleanupPrefix+rand.Text())
			requireOK(t, root.Mkdir(dir, 0700))
			isolated := path.Join(dir, rand.Text())
			requireOK(t, root.Rename(exe, isolated))
			data := "arknights 1.0"
			switch kind {
			case "conflict":
				requireOK(t, root.WriteFile(exe, []byte("personal"), 0600))
			case "copy":
				requireOK(t, root.Rename(isolated, "saved"))
				requireOK(t, root.WriteFile(isolated, []byte(data), 0600))
			case "changed":
				data = "arknights 9.0"
				requireOK(t, root.WriteFile(isolated, []byte(data), 0600))
			case "hardlink":
				requireOK(t, root.Link(isolated, "alias"))
			case "linked-dir":
				requireOK(t, root.Rename(dir, dir+".saved"))
				requireOK(t, root.Symlink(path.Base(dir)+".saved", dir))
			case "unrelated-dir":
				other := path.Join(path.Dir(exe), cleanupPrefix+"personal")
				requireOK(t, root.Rename(dir, other))
				isolated = path.Join(other, path.Base(isolated))
			}
			next := New(m.root)
			pending, err := next.LoadRecord(Arknights)
			if !errors.Is(err, ErrUninstallPending) {
				t.Fatal(err)
			}
			requireOK(t, next.Uninstall(t.Context(), pending))
			if kind == "original" || kind == "conflict" {
				requireGone(t, root, isolated)
				if kind == "conflict" {
					requireBytes(t, root, exe, "personal")
				}
			} else {
				requireBytes(t, root, isolated, data)
			}
			requireGone(t, root, "completed.json")
		})
	}
}
