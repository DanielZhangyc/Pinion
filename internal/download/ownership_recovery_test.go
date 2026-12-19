package download

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha1"
	"encoding/json"
	"errors"
	"os"
	"path"
	"syscall"
	"testing"
	"time"
)

func TestOwnershipOrigin(t *testing.T) {
	for _, mode := range []string{"replacement", "preexisting", "switch", "switch-volume", "extra"} {
		t.Run(mode, func(t *testing.T) {
			m := storageManager(t)
			root := installationRoot(t, m, Arknights)
			p, base := localPlan(t, root, Arknights, "1.0")
			game := path.Join(base, "game")
			requireOK(t, makeDirs(root, game))
			name := path.Join(game, "config.ini")
			proof := path.Join(base, proofName)
			if mode == "preexisting" {
				requireOK(t, root.WriteFile(name, []byte("settings"), 0600))
			}
			if mode == "extra" {
				requireOK(t, root.WriteFile(path.Join(game, "extra.save"), []byte("mine"), 0600))
				requireOK(t, root.Mkdir(proof, 0700))
			}
			var unlock []func()
			switchBack := mode == "switch" || mode == "switch-volume"
			if switchBack {
				for i := range 2 {
					unlock = append(unlock, protectPack(t, root, packName(base, i)))
				}
			}
			r, err := m.Install(t.Context(), p, func(e Progress) {
				if mode == "replacement" && e.Stage == StageVerifying && e.DoneBytes == 0 {
					name = path.Join(game, "Arknights.exe")
					requireOK(t, root.Rename(name, "original"))
					requireOK(t, root.WriteFile(name, []byte("arknights 1.0"), 0600))
				}
			})
			requireOK(t, err)
			if switchBack {
				legacyRecords(t, root, r)
				requireOK(t, root.Remove(proof))
				requireOK(t, root.WriteFile("incoming", []byte("settings"), 0600))
				requireOK(t, root.Rename("incoming", name))
				for _, release := range unlock {
					release()
				}
				if mode == "switch-volume" {
					first := packName(base, 0)
					data, err := root.ReadFile(first)
					requireOK(t, err)
					requireOK(t, root.Rename(first, "original-pack"))
					requireOK(t, root.WriteFile(first, data, 0600))
				}
				b, other := localPlan(t, root, Arknights, "1.1")
				b.Version = p.Version
				qualified, err := prepareVersion(root, b)
				requireOK(t, err)
				requireOK(t, root.Rename(path.Join(other, "cache"), path.Join(qualified, "cache")))
				_, err = m.Install(t.Context(), b, nil)
				requireOK(t, err)
				restored, err := New(m.root).Install(t.Context(), p, nil)
				requireOK(t, err)
				if !restored.CompletedAt.After(r.CompletedAt) {
					t.Fatal("activation did not refresh")
				}
				if mode == "switch-volume" {
					result := maintain(t, New(m.root), Arknights)
					if result.Removed != 0 || result.Err == nil {
						t.Fatalf("offered or removed replacement after switch: %+v", result)
					}
					for i, pack := range p.Packs {
						requireOK(t, verifyFile(t.Context(), root, packName(base, i), pack.Size, pack.MD5))
					}
					requireOK(t, verifyFile(t.Context(), root, "original-pack", p.Packs[0].Size, p.Packs[0].MD5))
					return
				}
			}
			if mode == "extra" {
				if r.CleanupWarning == nil {
					t.Fatal("no warning")
				}
				requireOK(t, root.Remove(proof))
			}
			if mode == "switch" || mode == "extra" {
				result := maintain(t, New(m.root), Arknights)
				if result.Err != nil || result.Removed != 2 {
					t.Fatal(result)
				}
			}
			reopened := installationRoot(t, New(m.root), Arknights)
			if mode == "extra" {
				requireBytes(t, reopened, path.Join(game, "extra.save"), "mine")
				requireProof(t, reopened, base, "Arknights.exe", "config.ini")
				return
			}
			r, err = New(m.root).LoadRecord(Arknights)
			requireOK(t, err)
			files, err := loadOwnership(reopened, r)
			requireOK(t, err)
			if v, ok := files[path.Base(name)]; ok {
				info, err := root.Stat(name)
				requireOK(t, err)
				if identifyVolume(info, v.MD5) == v {
					t.Fatal("claimed identical external file", name)
				}
			}
			if mode == "replacement" {
				requireProof(t, reopened, base, "config.ini")
				requireBytes(t, reopened, name, "arknights 1.0")
			} else {
				requireProof(t, reopened, base, "Arknights.exe")
				requireBytes(t, reopened, name, "settings")
			}
		})
	}
}

func TestOwnershipInterrupted(t *testing.T) {
	for _, replace := range []bool{false, true} {
		m := storageManager(t)
		root := installationRoot(t, m, Arknights)
		p, base := localPlan(t, root, Arknights, "1.0")
		ctx, cancel := context.WithCancel(t.Context())
		_, err := m.Install(ctx, p, func(e Progress) {
			if e.Stage == StageVerifying {
				cancel()
			}
		})
		cancel()
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		requireGone(t, root, path.Join(base, proofName))
		name := path.Join(base, "game/config.ini")
		if replace {
			requireOK(t, root.Rename(name, "old"))
			requireOK(t, root.WriteFile(name, []byte("settings"), 0600))
		}
		info, err := root.Stat(name)
		requireOK(t, err)
		r, err := New(m.root).Install(t.Context(), p, nil)
		requireOK(t, err)
		requireOK(t, r.CleanupWarning)
		reopened := installationRoot(t, New(m.root), Arknights)
		requireProof(t, reopened, base, "Arknights.exe")
		files, err := loadOwnership(reopened, r)
		requireOK(t, err)
		if _, ok := files["config.ini"]; ok == replace {
			t.Fatal("wrong ownership on resume", replace)
		}
		after, err := root.Stat(name)
		requireOK(t, err)
		if !os.SameFile(info, after) {
			t.Fatal("resume overwrote a matching file")
		}
	}
}

func TestOwnershipStandalone(t *testing.T) {
	for _, switched := range []bool{false, true} {
		m := storageManager(t)
		root, base := retainedInstall(t, m, Arknights, true)
		requireOK(t, root.Remove(path.Join(base, proofName)))
		c, s := cacheCandidate(t, m, Arknights)
		requireOK(t, s.verifyVolumes(t.Context(), root))
		requireOK(t, s.saveLegacyReceipt(root))
		requireOK(t, syscall.Flock(int(c.lock.Fd()), syscall.LOCK_UN))
		name := path.Join(base, legacyReceiptFile)
		old, err := root.ReadFile(name)
		requireOK(t, err)
		if bytes.Contains(old, []byte("ownership_sha256")) {
			t.Fatal("unexpected proof")
		}
		if switched {
			// Older clients refreshed both completion times on reactivation
			// without changing the original standalone receipt.
			requireOK(t, root.WriteFile("incoming", []byte("settings"), 0600))
			requireOK(t, root.Rename("incoming", path.Join(base, "game/config.ini")))
			requireOK(t, root.WriteFile(path.Join(base, "game/extra.save"), []byte("mine"), 0600))
			r := s.record
			r.CompletedAt = time.Now().UTC()
			legacyRecords(t, root, r)
		}
		result := maintain(t, New(m.root), Arknights)
		if result.Err != nil || result.Removed != 2 {
			t.Fatal(result)
		}
		requireBytes(t, root, name, string(old))
		if switched {
			r, err := New(m.root).LoadRecord(Arknights)
			requireOK(t, err)
			files, err := loadOwnership(root, r)
			requireOK(t, err)
			if _, ok := files["config.ini"]; ok {
				t.Fatal("ignored older receipt cutoff")
			}
			requireBytes(t, root, path.Join(base, "game/extra.save"), "mine")
			requireProof(t, root, base, "Arknights.exe")
			continue
		}
		requireProof(t, installationRoot(t, New(m.root), Arknights), base, "Arknights.exe", "config.ini")
	}
}

// Repack the same official-format metadata in a real local AE-2 ZIP member.
func encryptedPatch(t *testing.T, root *os.Root, base string, p *Plan) {
	t.Helper()
	pp := p.patch
	cache := patchCacheBase(base, pp)
	a := &localArchive{root: root, packs: p.Packs, base: cache}
	zr, err := zip.NewReader(a, p.DownloadBytes)
	requireOK(t, err)
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, f := range zr.File {
		if f.Name != "package_files" {
			requireOK(t, w.Copy(f))
			continue
		}
		data, err := readPatchMetadata(t.Context(), f, "")
		requireOK(t, err)
		pp.password = "local-test"
		salt := []byte("0123456789abcdef")
		key, err := pbkdf2.Key(sha1.New, pp.password, salt, 1000, 66)
		requireOK(t, err)
		block, err := aes.NewCipher(key[:32])
		requireOK(t, err)
		(&patchCTR{block: block, used: aes.BlockSize}).XORKeyStream(data, data)
		mac := hmac.New(sha1.New, key[32:64])
		_, err = mac.Write(data)
		requireOK(t, err)
		raw := bytes.Join([][]byte{salt, key[64:], data, mac.Sum(nil)[:10]}, nil)
		out, err := w.CreateRaw(&zip.FileHeader{Name: f.Name, Method: 99, Flags: 1, Extra: []byte{1, 0x99, 7, 0, 2, 0, 'A', 'E', 3, 0, 0}, CompressedSize64: uint64(len(raw)), UncompressedSize64: uint64(len(data))})
		requireOK(t, err)
		_, err = out.Write(raw)
		requireOK(t, err)
	}
	requireOK(t, w.Close())
	requireOK(t, a.Close())
	p.DownloadBytes = int64(buf.Len())
	zr, err = zip.NewReader(bytes.NewReader(buf.Bytes()), p.DownloadBytes)
	requireOK(t, err)
	p.archiveFiles, pp.expanded, err = inspectPatchArchive(zr)
	requireOK(t, err)
	var volumes []verifiedVolume
	for i, data := range [][]byte{buf.Bytes()[:buf.Len()/2], buf.Bytes()[buf.Len()/2:]} {
		p.Packs[i].MD5 = sumMD5(data)
		p.Packs[i].Size = int64(len(data))
		volumes = append(volumes, verifiedVolume{MD5: p.Packs[i].MD5, Size: p.Packs[i].Size})
		requireOK(t, root.WriteFile(packName(cache, i), data, 0600))
	}
	pp.identity = volumeGroupID(volumes)
	requireOK(t, root.Rename(cache, patchCacheBase(base, pp)))
	requireOK(t, p.validate(true))
}

func TestOwnershipPatchRecovery(t *testing.T) {
	for _, mode := range []string{"remaining", "encrypted", "preexisting", "altered"} {
		t.Run(mode, func(t *testing.T) {
			m := storageManager(t)
			root := installationRoot(t, m, Endfield)
			first, _ := localPlan(t, root, Endfield, "1.0")
			old, err := m.Install(t.Context(), first, nil)
			requireOK(t, err)
			pp := &patchPlan{oldVersion: old.Version, oldManifest: old.ManifestMD5}
			p, base := splitPlan(t, root, Endfield, "2.0", pp, true)
			proof := path.Join(base, proofName)
			if mode == "encrypted" || mode == "altered" {
				encryptedPatch(t, root, base, &p)
				requireOK(t, root.Mkdir(proof, 0700))
			}
			cache := patchCacheBase(base, pp)
			for _, dir := range []string{"game", "patch-staging"} {
				requireOK(t, makeDirs(root, path.Join(base, dir)))
			}
			if mode == "preexisting" {
				requireOK(t, root.WriteFile(path.Join(base, "game/Endfield.exe"), []byte(string(Endfield)+" 2.0"), 0600))
			}
			lock, err := root.Open(".lock")
			requireOK(t, err)
			defer lock.Close()
			requireOK(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
			receipt := &volumeReceipt{Differential: pp.identity, Volumes: make([]verifiedVolume, len(p.Packs))}
			release := protectPack(t, root, packName(cache, 1))
			defer release()
			for i, pack := range p.Packs {
				requireOK(t, m.fetchVolume(t.Context(), root, pack, packName(cache, i), &receipt.Volumes[i], nil))
			}
			r, err := applyPatch(t.Context(), root, p, base, old, receipt, func(string, string, int64, int64) {})
			requireOK(t, err)
			requireOK(t, lock.Close())
			release()
			if mode == "preexisting" {
				files, err := loadOwnership(installationRoot(t, New(m.root), Endfield), r)
				requireOK(t, err)
				if _, ok := files["Endfield.exe"]; ok {
					t.Fatal("claimed preexisting patch target")
				}
				if err := New(m.root).Uninstall(t.Context(), r); !errors.Is(err, ErrUninstallUnsafe) {
					t.Fatalf("unproven active program: %v", err)
				}
				next, dir := localPlan(t, root, Endfield, "3.0")
				_, err = m.Install(t.Context(), next, nil)
				requireOK(t, err)
				current, err := New(m.root).LoadRecord(Endfield)
				requireOK(t, err)
				requireOK(t, New(m.root).Uninstall(t.Context(), current))
				requireGone(t, root, "completed.json")
				requireGone(t, root, path.Join(dir, "game/Endfield.exe"))
				requireGone(t, root, "versions/1.0/game/Endfield.exe")
				requireBytes(t, root, path.Join(base, "game/Endfield.exe"), "endfield 2.0")
				requireBytes(t, root, path.Join(base, "game/game_files"), "")
				requireOK(t, verifyFile(t.Context(), root, packName(cache, 1), p.Packs[1].Size, p.Packs[1].MD5))
				_, err = loadOwnership(root, r)
				requireOK(t, err)
				return
			}
			count := 2
			if mode == "remaining" {
				if !errors.Is(r.CleanupWarning, syscall.EPERM) {
					t.Fatal(r.CleanupWarning)
				}
				requireGone(t, root, packName(cache, 0))
				r.Receipt.Ownership = ""
				raw, err := json.Marshal(r)
				requireOK(t, err)
				requireOK(t, atomicWrite(root, path.Join(base, "completed.json"), raw))
				requireOK(t, atomicWrite(root, "completed.json", raw))
				count = 1
			} else if r.CleanupWarning == nil {
				t.Fatal("no publication warning")
			}
			requireOK(t, root.Remove(proof))
			if mode == "altered" {
				name := path.Join(base, "game/package_files")
				data, err := root.ReadFile(name)
				requireOK(t, err)
				requireOK(t, root.WriteFile("incoming", data, 0600))
				requireOK(t, root.Rename("incoming", name))
				result := maintain(t, New(m.root), Endfield)
				if !errors.Is(result.Err, ErrStorageChanged) || result.Removed != 0 {
					t.Fatal(result)
				}
				for i, pack := range p.Packs {
					requireOK(t, verifyFile(t.Context(), root, packName(cache, i), pack.Size, pack.MD5))
				}
				requireGone(t, root, proof)
				return
			}
			result := maintain(t, New(m.root), Endfield)
			if result.Err != nil || result.Removed != count {
				t.Fatal(result)
			}
			reopened := installationRoot(t, New(m.root), Endfield)
			requireProof(t, reopened, base, "Endfield.exe")
			if mode == "encrypted" {
				requireProof(t, reopened, base, "game_files", "package_files")
			}
		})
	}
}
