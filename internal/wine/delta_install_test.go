package wine

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func deltaFixture(t *testing.T) (string, string, PackageDescriptor, string, string, *ChannelDelta) {
	t.Helper()
	shared := make([]byte, 256<<10)
	if _, err := rand.Read(shared); err != nil {
		t.Fatal(err)
	}
	build := func(id string) (string, string, PackageDescriptor) {
		src := writeFakeRuntime(t, t.TempDir(), id, true)
		for _, rel := range []string{"share/wine/mono/mono", "share/wine/gecko/gecko", "lib/gstreamer-1.0/gst", "lib/gstreamer-deps/deps", "media/shared"} {
			path := filepath.Join(src, rel)
			if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
				t.Fatal(err)
			}
			body := []byte(rel)
			if rel == "media/shared" {
				body = shared
			}
			if err := os.WriteFile(path, body, 0600); err != nil {
				t.Fatal(err)
			}
		}
		if id == "r1" {
			if err := os.WriteFile(filepath.Join(src, "deleted"), []byte("old"), 0600); err != nil {
				t.Fatal(err)
			}
		} else {
			if err := os.Chmod(filepath.Join(src, "media/shared"), 0751); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(filepath.Join(src, "media"), 0750); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(src, "added"), []byte("new"), 0644); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("media/shared", filepath.Join(src, "link")); err != nil {
				t.Fatal(err)
			}
		}
		resources := t.TempDir()
		d, err := PackageRuntime(t.Context(), src, resources, testRelease(id).URL)
		if err != nil {
			t.Fatal(err)
		}
		rt, err := Provision(t.Context(), ProvisionOptions{InstallRoot: filepath.Join(t.TempDir(), "Runtime"), ResourcesDir: resources}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return resources, rt.Root, d
	}
	res1, old, _ := build("r1")
	res2, full, d := build("r2")
	archive := filepath.Join(t.TempDir(), "delta.tar.gz")
	delta, err := BuildDelta(t.Context(), old, full, d, archive)
	if err != nil || delta == nil {
		t.Fatal(delta, err)
	}
	return res1, res2, d, full, archive, delta
}

func compareTrees(t *testing.T, want, got string) {
	t.Helper()
	snapshot := func(root string) map[string]string {
		entries := map[string]string{}
		err := filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if path == root {
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			info, err := e.Info()
			if err != nil {
				return err
			}
			var content string
			if info.Mode().IsRegular() {
				content, err = packageFileDigest(t.Context(), path)
			} else if info.Mode()&os.ModeSymlink != 0 {
				content, err = os.Readlink(path)
			}
			entries[rel] = fmt.Sprintf("%v:%s", info.Mode(), content)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return entries
	}
	a, b := snapshot(want), snapshot(got)
	if len(a) != len(b) {
		t.Fatalf("members %d vs %d", len(a), len(b))
	}
	for name, v := range a {
		if b[name] != v {
			t.Errorf("%s: %s vs %s", name, v, b[name])
		}
	}
}

func TestDeltaInstall(t *testing.T) {
	key := testChannel(t)
	res1, res2, d, full, archive, delta := deltaFixture(t)
	data, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	fullData, err := os.ReadFile(filepath.Join(res2, d.Archive))
	if err != nil {
		t.Fatal(err)
	}
	r := testRelease(d.ID)
	r.Size, r.SHA256, r.ManifestSHA256, r.UnpackedSize = d.Size, d.SHA256, d.ManifestSHA256, d.UnpackedSize
	r.Deltas = []ChannelDelta{*delta}
	for _, mode := range []string{"ok", "missing", "changed", "unsafe", "swap", "critical", "withdraw", "release", "404", "pause", "corrupt", "403", "preferFull", "equal", "cancel", "fresh", "resume", "resumeWithdraw", "alreadyActive", "replacePart"} {
		t.Run(mode, func(t *testing.T) {
			ctx := WithAppVersion(t.Context(), "0.4.0")
			root := filepath.Join(t.TempDir(), "Runtime")
			var old Runtime
			if mode != "fresh" {
				var err error
				old, err = Provision(ctx, ProvisionOptions{InstallRoot: root, ResourcesDir: res1}, nil)
				if err != nil {
					t.Fatal(err)
				}
			}
			p, err := acceptChannel(ctx, root, testEnvelope(t, key, 1, r))
			if err != nil {
				t.Fatal(err)
			}
			opts := ProvisionOptions{InstallRoot: root, ResourcesDir: res1, RemoteTarget: p.selectTarget("v0.4.0", d)}
			if opts.RemoteTarget == nil {
				t.Fatal("same ID target unavailable")
			}
			shared := filepath.Join(old.Root, "media/shared")
			var prefix int
			switch mode {
			case "resume", "resumeWithdraw", "alreadyActive":
				payload := filepath.Join(t.TempDir(), "payload")
				if err := os.Mkdir(payload, 0700); err != nil {
					t.Fatal(err)
				}
				file, err := os.Open(archive)
				if err != nil {
					t.Fatal(err)
				}
				_, err = rebuildPackage(ctx, file, payload, d, old.Root, delta, func(string, int64, int64) {})
				if err := errors.Join(err, file.Close()); err != nil {
					t.Fatal(err)
				}
				// Simulate process exit between the two publication renames.
				if err := publishPayload(payload, filepath.Join(root, d.ID), delta); err != nil {
					t.Fatal(err)
				}
				if mode == "alreadyActive" {
					if _, err := activatePackage(root, d.ID); err != nil {
						t.Fatal(err)
					}
				}
				if mode != "resume" {
					without := r
					without.Deltas = nil
					if _, err := acceptChannel(ctx, root, testEnvelope(t, key, 2, without)); err != nil {
						t.Fatal(err)
					}
				}
			case "missing":
				err = os.Remove(shared)
			case "changed":
				err = os.WriteFile(shared, []byte("changed"), 0600)
			case "unsafe":
				if err := os.Rename(filepath.Dir(shared), filepath.Join(old.Root, "other")); err != nil {
					t.Fatal(err)
				}
				err = os.Symlink("other", filepath.Dir(shared))
			case "critical":
				err = os.Remove(filepath.Join(old.Root, "bin/wine"))
			case "preferFull", "equal":
				prefix = len(fullData) - len(data)
				if mode == "preferFull" {
					prefix++
				}
				if err := os.Mkdir(filepath.Join(root, ".downloads"), 0700); err != nil {
					t.Fatal(err)
				}
				err = os.WriteFile(filepath.Join(root, ".downloads", d.SHA256+".tar.gz.part"), fullData[:prefix], 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			var fullGET, deltaGET atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				switch "https://example.com" + req.URL.Path {
				case d.URL:
					fullGET.Add(1)
					if prefix > 0 {
						if req.Header.Get("Range") != fmt.Sprintf("bytes=%d-", prefix) {
							t.Error("wrong range")
						}
						w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", prefix, len(fullData)-1, len(fullData)))
						w.Header().Set("Content-Length", fmt.Sprint(len(fullData)-prefix))
						w.WriteHeader(206)
					}
					if _, err := w.Write(fullData[prefix:]); err != nil {
						t.Error(err)
					}
				case delta.URL:
					deltaGET.Add(1)
					switch mode {
					case "404", "pause":
						w.WriteHeader(404)
						return
					case "403":
						w.WriteHeader(403)
						return
					case "corrupt", "replacePart":
						if _, err := io.Copy(w, bytes.NewReader(make([]byte, len(data)))); err != nil {
							t.Error(err)
						}
						return
					}
					if _, err := w.Write(data); err != nil {
						t.Error(err)
					}
				default:
					t.Error(req.URL)
					w.WriteHeader(400)
				}
			}))
			defer server.Close()
			useTestServer(t, server)
			run, cancel := context.WithCancel(ctx)
			defer cancel()
			var notices int
			var copying, revoked, verified bool
			part := filepath.Join(root, ".downloads", delta.SHA256+".tar.gz.part")
			rt, err := Provision(run, opts, func(progress ProvisionProgress) {
				if mode == "replacePart" && progress.Stage == "verifying" && progress.Completed == 0 && progress.Total == delta.Size {
					if err := os.Rename(part, part+".old"); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(part, []byte("replacement"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				if mode == "swap" && progress.Stage == "verifying" && progress.Completed == 0 {
					outside := filepath.Join(t.TempDir(), "old")
					if err := os.Rename(old.Root, outside); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(outside, old.Root); err != nil {
						t.Fatal(err)
					}
				}
				if progress.Stage == "verifying" && progress.Total == delta.Size {
					verified = true
				}
				if progress.Stage == "copying" {
					copying = true
					if mode == "cancel" {
						cancel()
					}
					if !revoked && (mode == "withdraw" || mode == "release") {
						revoked = true
						without := r
						without.Deltas = nil
						raw := testEnvelope(t, key, 2, without)
						if mode == "release" {
							raw = testEnvelope(t, key, 2)
						}
						if _, err := acceptChannel(ctx, root, raw); err != nil {
							t.Fatal(err)
						}
					}
				}
				if progress.Stage == "fallback" {
					notices++
					if !strings.HasPrefix(progress.Message, "增量更新无法应用（") || progress.Total != d.Size {
						t.Error(progress)
					}
					if mode == "pause" {
						cancel()
					}
				}
			})
			if mode == "pause" {
				if !errors.Is(err, context.Canceled) || fullGET.Load() != 0 {
					t.Fatal(err)
				}
				rt, err = Provision(ctx, opts, nil)
			}
			switch mode {
			case "replacePart":
				if !errors.Is(err, os.ErrPermission) || notices != 0 || fullGET.Load() != 0 || prefixFile(t, filepath.Dir(part), filepath.Base(part)) != "replacement" {
					t.Fatalf("cleanup error %v notices %d full %d", err, notices, fullGET.Load())
				}
				if _, err := os.Lstat(filepath.Join(root, ".full-"+d.SHA256)); !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
				return
			case "unsafe", "swap", "critical", "release", "403", "cancel":
				if err == nil || notices != 0 || fullGET.Load() != 0 {
					t.Fatalf("unexpected fallback %v %d %d", err, notices, fullGET.Load())
				}
				if mode == "critical" && (!errors.Is(err, ErrRuntimeDamaged) || deltaGET.Load() != 0) {
					t.Fatal(err)
				}
				if (mode == "unsafe" || mode == "swap") && !errors.Is(err, errUnsafeSource) {
					t.Fatal(err)
				}
				if mode == "release" && !errors.Is(err, ErrReleaseWithdrawn) {
					t.Fatal(err)
				}
				if mode == "cancel" && !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				return
			}
			if err != nil || rt.ID() != d.ID {
				t.Fatal(rt, err)
			}
			switch mode {
			case "resume", "resumeWithdraw", "alreadyActive":
				want := 0
				if mode == "resumeWithdraw" {
					want = 1
				}
				if int(fullGET.Load()) != want || deltaGET.Load() != 0 || notices != want {
					t.Fatal(fullGET.Load(), deltaGET.Load(), notices)
				}
			case "ok", "equal":
				if !verified || !copying || fullGET.Load() != 0 || deltaGET.Load() != 1 || notices != 0 {
					t.Fatal(verified, copying, fullGET.Load(), deltaGET.Load(), notices)
				}
				a, err := os.Stat(shared)
				if err != nil {
					t.Fatal(err)
				}
				b, err := os.Stat(filepath.Join(rt.Root, "media/shared"))
				if err != nil || os.SameFile(a, b) || a.Mode().Perm() != 0600 || b.Mode().Perm() != 0751 {
					t.Fatalf("mode/identity %v %v %v", a, b, err)
				}
			case "fresh", "preferFull":
				if fullGET.Load() != 1 || deltaGET.Load() != 0 || notices != 0 {
					t.Fatal(fullGET.Load(), deltaGET.Load(), notices)
				}
			default:
				if fullGET.Load() != 1 || deltaGET.Load() != 1 || notices != 1 {
					t.Fatal(fullGET.Load(), deltaGET.Load(), notices)
				}
			}
			compareTrees(t, full, rt.Root)
		})
	}
}
