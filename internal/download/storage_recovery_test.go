package download

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"strings"
	"syscall"
	"testing"
)

func TestStorageBackupIsNotAnInstall(t *testing.T) {
	for _, kind := range []string{"config.ini", "Arknights.exe"} {
		t.Run(kind, func(t *testing.T) {
			m := storageManager(t)
			root := installationRoot(t, m, Arknights)
			var buf bytes.Buffer
			w := zip.NewWriter(&buf)
			out, err := w.Create(kind)
			requireOK(t, err)
			data := "settings"
			if kind == "Arknights.exe" {
				data = "arknights 1.0"
			}
			_, err = out.Write([]byte(data))
			requireOK(t, err)
			requireOK(t, w.Close())
			parts := [][]byte{buf.Bytes()[:buf.Len()/2], buf.Bytes()[buf.Len()/2:]}
			for i, part := range parts {
				requireOK(t, root.WriteFile([]string{"backup1", "backup2"}[i], part, 0600))
			}
			p, base := localPlan(t, root, Arknights, "1.0")
			record, err := m.Install(t.Context(), p, nil)
			requireOK(t, err)
			legacyRecords(t, root, record)
			for i, name := range []string{"backup1", "backup2"} {
				requireOK(t, root.Rename(name, packName(base, i)))
			}
			s := scanTestStorage(t, m)
			result := s.CleanChannel(t.Context(), Arknights)
			if s.Channels[Arknights].Volumes != 0 || result.Removed != 0 {
				t.Fatalf("backup offered or deleted: %+v", result)
			}
			for i, part := range parts {
				requireBytes(t, root, packName(base, i), string(part))
			}
		})
	}
}

func TestStorageReceiptWriteInterrupted(t *testing.T) {
	// Confine the actual kernel file size limit to this test's subprocess.
	if os.Getenv("PINION_TEST_RECEIPT_LIMIT") != "1" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestStorageReceiptWriteInterrupted$")
		cmd.Env = append(os.Environ(), "PINION_TEST_RECEIPT_LIMIT=1")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, output)
		}
		return
	}
	m := storageManager(t)
	root, base := retainedInstall(t, m, Arknights, true)
	s := scanTestStorage(t, m)
	var original syscall.Rlimit
	requireOK(t, syscall.Getrlimit(syscall.RLIMIT_FSIZE, &original))
	limited := original
	limited.Cur = 32
	signal.Ignore(syscall.SIGXFSZ)
	requireOK(t, syscall.Setrlimit(syscall.RLIMIT_FSIZE, &limited))
	r := s.CleanChannel(t.Context(), Arknights)
	requireOK(t, syscall.Setrlimit(syscall.RLIMIT_FSIZE, &original))
	if r.Removed != 0 || !errors.Is(r.Err, syscall.EFBIG) {
		t.Fatalf("expected EFBIG, got %+v", r)
	}
	requireGone(t, root, path.Join(base, legacyReceiptFile))
	retry := scanTestStorage(t, m).CleanChannel(t.Context(), Arknights)
	if retry.Err != nil || retry.Removed != 2 {
		t.Fatalf("receipt retry %+v", retry)
	}
}

func TestStorageReceiptNoReplace(t *testing.T) {
	m := storageManager(t)
	root, base := retainedInstall(t, m, Arknights, true)
	s := scanTestStorage(t, m)
	candidate := s.candidates[Arknights]
	requireOK(t, candidate.verifyVolumes(t.Context(), root))
	name := path.Join(base, legacyReceiptFile)
	requireOK(t, root.WriteFile(name, []byte("other writer"), 0600))
	if err := candidate.saveLegacyReceipt(root); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	requireBytes(t, root, name, "other writer")
}

func TestStorageSameVersionSwitch(t *testing.T) {
	for _, partial := range []bool{false, true} {
		m := storageManager(t)
		root := installationRoot(t, m, Arknights)
		a, base := localPlan(t, root, Arknights, "1.0")
		first := protectPack(t, root, packName(base, 0))
		second := protectPack(t, root, packName(base, 1))
		record, err := m.Install(t.Context(), a, nil)
		requireOK(t, err)
		first()
		if !partial {
			second()
		}
		legacyRecords(t, root, record)
		result := scanTestStorage(t, m).CleanChannel(t.Context(), Arknights)
		if partial && result.Removed != 1 || !partial && result.Removed != 2 {
			t.Fatal(result)
		}
		second()
		b, other := localPlan(t, root, Arknights, "1.1")
		b.Version = a.Version
		qualified, err := prepareVersion(root, b)
		requireOK(t, err)
		requireOK(t, root.Rename(path.Join(other, "cache"), path.Join(qualified, "cache")))
		_, err = m.Install(t.Context(), b, nil)
		requireOK(t, err)
		restored, err := m.Install(t.Context(), a, nil)
		requireOK(t, err)
		if restored.CompletedAt.Equal(record.CompletedAt) {
			t.Fatal("did not switch")
		}
		s := scanTestStorage(t, m)
		if s.Partial {
			t.Errorf("partial=%v: %+v", partial, s.Channels)
		}
		if partial {
			retry := s.CleanChannel(t.Context(), Arknights)
			if retry.Err != nil || retry.Removed != 1 {
				t.Fatal(retry)
			}
		} else if s.Channels[Arknights].Volumes != 0 {
			t.Fatal(s.Channels)
		}
	}
}

func TestStorageLegacyPatchSameVersionSwitch(t *testing.T) {
	for _, kind := range []string{"original", "identical-replacement"} {
		t.Run(kind, func(t *testing.T) {
			m := storageManager(t)
			root, base, cache := retainedPatch(t, m, false)
			// Both the patch and its original base predate installation proofs.
			for _, dir := range []string{"versions/1.0", base} {
				requireOK(t, root.Remove(path.Join(dir, ownershipFile)))
				entries, err := readStorageDir(root, dir)
				requireOK(t, err)
				for _, entry := range entries {
					if strings.HasPrefix(entry.Name(), ".pinion-") {
						t.Fatalf("unexpected legacy evidence: %s/%s", dir, entry.Name())
					}
				}
			}
			const previous = "versions/1.0/completed.json"
			raw, err := root.ReadFile(previous)
			requireOK(t, err)
			var old Record
			requireOK(t, json.Unmarshal(raw, &old))
			old.InstalledNS, old.Receipt = 0, nil
			raw, err = json.Marshal(old)
			requireOK(t, err)
			requireOK(t, atomicWrite(root, previous, raw))
			current, err := m.LoadRecord(Endfield)
			requireOK(t, err)
			current.InstalledNS = 0
			legacyRecords(t, root, current)
			original, err := m.LoadRecord(Endfield)
			requireOK(t, err)
			raw, err = root.ReadFile("completed.json")
			requireOK(t, err)
			requireBytes(t, root, path.Join(base, "completed.json"), string(raw))
			// splitPlan writes its packs. Resolve the same target in a separate
			// root so switching back never recreates A's cache.
			scratch := installationRoot(t, storageManager(t), Endfield)
			a, _ := splitPlan(t, scratch, Endfield, original.Version, &patchPlan{}, false)
			if original.InstalledNS != 0 || original.Receipt != nil || original.ManifestMD5 != a.ManifestMD5 || patchCacheBase(base, a.patch) != cache {
				t.Fatal("expected the original legacy patch")
			}
			b, other := localPlan(t, root, Endfield, "2.1")
			b.Version = a.Version
			qualified, err := prepareVersion(root, b)
			requireOK(t, err)
			requireOK(t, root.Rename(path.Join(other, "cache"), path.Join(qualified, "cache")))
			active, err := m.Install(t.Context(), b, nil)
			requireOK(t, err)
			if active.ManifestMD5 == original.ManifestMD5 || active.Version != original.Version {
				t.Fatal("expected a different manifest of the same version")
			}
			first, second := packName(cache, 0), packName(cache, 1)
			data, err := root.ReadFile(first)
			requireOK(t, err)
			tail, err := root.ReadFile(second)
			requireOK(t, err)
			if kind == "identical-replacement" {
				requireOK(t, root.WriteFile("incoming", data, 0600))
				requireOK(t, root.Rename("incoming", first))
			}
			before, err := root.Lstat(first)
			requireOK(t, err)
			restored, err := New(m.root).Install(t.Context(), a, nil)
			requireOK(t, err)
			if restored.ManifestMD5 != original.ManifestMD5 || restored.Directory != original.Directory {
				t.Fatal("did not switch back to A")
			}
			reopened, err := root.Lstat(first)
			requireOK(t, err)
			if !os.SameFile(before, reopened) {
				t.Fatal("switching back replaced the cached volume")
			}
			requireBytes(t, root, first, string(data))
			for attempt := range 2 {
				s := scanTestStorage(t, New(m.root))
				result := s.CleanChannel(t.Context(), Endfield)
				t.Logf("pass %d: offered=%d cleanup=%+v", attempt, s.Channels[Endfield].Volumes, result)
				if kind == "original" {
					if attempt == 0 && (result.Err != nil || result.Removed != 2) {
						t.Fatal(result)
					}
					requireGone(t, root, first)
					requireGone(t, root, second)
					continue
				}
				if result.Removed != 0 || s.Channels[Endfield].Volumes != 0 {
					t.Errorf("offered or removed a replaced patch group: %+v", result)
				}
				requireBytes(t, root, first, string(data))
				requireBytes(t, root, second, string(tail))
				after, err := root.Lstat(first)
				requireOK(t, err)
				if !os.SameFile(before, after) {
					t.Fatal("replacement identity changed")
				}
			}
		})
	}
}

func TestStorageIsolatedRecovery(t *testing.T) {
	for _, kind := range []string{"original", "conflict", "identical-copy", "changed", "hardlink", "link", "linked-dir", "part", "unknown-dir"} {
		t.Run(kind, func(t *testing.T) {
			m := storageManager(t)
			root, base := retainedInstall(t, m, Endfield, false)
			name := packName(base, 0)
			requireOK(t, root.Remove(packName(base, 1)))
			dir := path.Join(path.Dir(name), ".pinion-cleanup-"+rand.Text())
			requireOK(t, root.Mkdir(dir, 0700))
			isolated := path.Join(dir, rand.Text())
			original, err := root.ReadFile(name)
			requireOK(t, err)
			requireOK(t, root.Rename(name, isolated))
			switch kind {
			case "part":
				requireOK(t, root.Rename(isolated, isolated+".part"))
				isolated += ".part"
			case "unknown-dir":
				other := path.Join(path.Dir(name), ".pinion-cleanup-notes")
				requireOK(t, root.Rename(dir, other))
				isolated = path.Join(other, path.Base(isolated))
			case "conflict":
				requireOK(t, root.WriteFile(name, []byte("replacement"), 0600))
			case "identical-copy":
				requireOK(t, root.Rename(isolated, "saved"))
				requireOK(t, root.WriteFile(isolated, original, 0600))
			case "changed":
				original[0] ^= 1
				requireOK(t, root.WriteFile(isolated, original, 0600))
			case "hardlink":
				requireOK(t, root.Link(isolated, "alias"))
			case "link":
				requireOK(t, root.Rename(isolated, name+".saved"))
				requireOK(t, root.Symlink("../"+path.Base(name)+".saved", isolated))
			case "linked-dir":
				requireOK(t, root.Rename(dir, path.Join(path.Dir(name), "other")))
				requireOK(t, root.Symlink("other", dir))
			}
			s := scanTestStorage(t, m)
			requireBytes(t, root, isolated, string(original))
			r := s.CleanChannel(t.Context(), Endfield)
			if kind == "original" || kind == "conflict" {
				if r.Removed != 1 || r.Err != nil {
					t.Fatal(r, s.Channels)
				}
				requireGone(t, root, isolated)
				if kind == "conflict" {
					requireBytes(t, root, name, "replacement")
				}
			} else {
				if r.Removed != 0 {
					t.Fatal(r)
				}
				requireBytes(t, root, isolated, string(original))
			}
		})
	}
}

func TestStorageCentralDirectoryOrder(t *testing.T) {
	m := storageManager(t)
	root := installationRoot(t, m, ArknightsBilibili)
	p, base := localPlan(t, root, ArknightsBilibili, "1.0")
	var data []byte
	for i := range p.Packs {
		part, err := root.ReadFile(packName(base, i))
		requireOK(t, err)
		data = append(data, part...)
	}
	a := bytes.Index(data, []byte("PK\x01\x02"))
	b := bytes.LastIndex(data, []byte("PK\x01\x02"))
	end := bytes.LastIndex(data, []byte("PK\x05\x06"))
	if a < 0 || b <= a || end < b {
		t.Fatal("missing directory")
	}
	swapped := append(bytes.Clone(data[b:end]), data[a:b]...)
	copy(data[a:end], swapped)
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	requireOK(t, err)
	p.archiveFiles, _, err = inspectPatchArchive(zr)
	requireOK(t, err)
	for i, part := range [][]byte{data[:len(data)/2], data[len(data)/2:]} {
		requireOK(t, root.WriteFile(packName(base, i), part, 0600))
		p.Packs[i].MD5 = sumMD5(part)
	}
	unlock1 := protectPack(t, root, packName(base, 0))
	unlock2 := protectPack(t, root, packName(base, 1))
	r, err := m.Install(t.Context(), p, nil)
	requireOK(t, err)
	unlock1()
	unlock2()
	legacyRecords(t, root, r)
	s := scanTestStorage(t, m)
	result := s.CleanChannel(t.Context(), ArknightsBilibili)
	if result.Err != nil || result.Removed != 2 {
		t.Fatal(result, s.Channels)
	}
}
