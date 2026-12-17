package wine

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLegacyRuntimeDirectory(t *testing.T) {
	key := testChannel(t)
	resources, d := buildUpgradePackage(t, "r3")
	r := testRelease(d.ID)
	r.Deltas = nil
	r.Size, r.UnpackedSize, r.SHA256, r.ManifestSHA256 = d.Size, d.UnpackedSize, d.SHA256, d.ManifestSHA256
	envelope := testEnvelope(t, key, 1, r)
	archive, err := os.ReadFile(filepath.Join(resources, d.Archive))
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []string{"ready", "repair", "reset", "channel", "download", "resume"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := WithAppVersion(t.Context(), "0.4.0")
			base := t.TempDir()
			t.Setenv("PINION_DATA_ROOT", base)
			root := filepath.Join(base, "Runtime")
			opts := ProvisionOptions{InstallRoot: root, ResourcesDir: resources}
			if err := os.Mkdir(root, 0700); err != nil {
				t.Fatal(err)
			}
			if scenario != "download" && scenario != "resume" {
				if _, err := Provision(ctx, opts, nil); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Chmod(root, 0755); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if info, err := os.Lstat(root); err != nil || info.Mode() != os.ModeDir|0755 {
					t.Errorf("root changed: %v %v", info, err)
				}
			})
			switch scenario {
			case "ready":
				stage, err := os.MkdirTemp(root, ".install-*")
				if err != nil {
					t.Fatal(err)
				}
				keep := filepath.Join(root, ".activate-123")
				if err := os.Mkdir(keep, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(keep, 0755); err != nil {
					t.Fatal(err)
				}
				rt, err := Provision(ctx, opts, nil)
				if err != nil || rt.ID() != d.ID {
					t.Fatal(rt, err)
				}
				if _, err := os.Stat(stage); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("cleanupReady left stage: %v", err)
				}
				if _, err := os.Stat(keep); err != nil {
					t.Fatalf("cleanupReady removed non-private directory: %v", err)
				}
			case "repair":
				if _, err := RepairInstalledLaunchCache(ctx); err != nil {
					t.Fatal(err)
				}
			case "reset":
				if err := os.Remove(filepath.Join(root, d.ID, "bin/wine")); err != nil {
					t.Fatal(err)
				}
				_, err := Provision(ctx, opts, nil)
				var damage *RuntimeDamageError
				if !errors.As(err, &damage) {
					t.Fatal(err)
				}
				opts.LockIdleGames = func(context.Context) (func() error, error) {
					return func() error { return nil }, nil
				}
				if rt, err := ResetAndProvision(ctx, opts, damage, nil); err != nil || rt.ID() != d.ID {
					t.Fatal(rt, err)
				}
			case "channel":
				server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					w.Write(envelope)
				}))
				defer server.Close()
				useTestServer(t, server)
				target, err := CheckChannel(ctx, root, false, "0.4.0", r.Descriptor())
				if err != nil || target == nil || target.ID() != d.ID {
					t.Fatal(target, err)
				}
				if state, _, err := readChannelState(root); err != nil || state.Sequence != 1 {
					t.Fatal(state.Sequence, err)
				}
			case "download", "resume":
				wantRange := ""
				if scenario == "resume" {
					wantRange = "bytes=17-"
					dir := filepath.Join(root, ".downloads")
					if err := os.Mkdir(dir, 0700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(dir, d.SHA256+".tar.gz.part"), archive[:17], 0600); err != nil {
						t.Fatal(err)
					}
				}
				server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					if got := req.Header.Get("Range"); got != wantRange {
						t.Errorf("Range %q, want %q", got, wantRange)
					}
					http.ServeContent(w, req, d.Archive, time.Time{}, bytes.NewReader(archive))
				}))
				defer server.Close()
				useTestServer(t, server)
				p, err := acceptChannel(ctx, root, envelope)
				if err != nil {
					t.Fatal(err)
				}
				opts.RemoteTarget = p.selectTarget("v0.4.0", r.Descriptor())
				opts.ResourcesDir = t.TempDir()
				if rt, err := Provision(ctx, opts, nil); err != nil || rt.ID() != d.ID {
					t.Fatal(rt, err)
				}
				for _, dir := range []string{".downloads", ".compat"} {
					path := filepath.Join(root, dir)
					if fi, err := os.Lstat(path); err != nil || fi.Mode() != os.ModeDir|0700 {
						t.Fatal(dir, err)
					}
					if err := os.Chmod(path, 0755); err != nil {
						t.Fatal(err)
					}
					if _, err := Provision(ctx, opts, nil); !errors.Is(err, os.ErrPermission) {
						t.Fatalf("non-private %s: %v", dir, err)
					}
					if err := os.Chmod(path, 0700); err != nil {
						t.Fatal(err)
					}
				}
			}
		})
	}
}

func TestUnsafeRuntimeDirectory(t *testing.T) {
	root := t.TempDir()
	for _, mode := range []os.FileMode{0775, 0777, 0722, 0720, 0702, 0500, 0700 | os.ModeSticky} {
		if err := os.Chmod(root, mode); err != nil {
			t.Fatal(err)
		}
		if _, err := lockChannel(root); !errors.Is(err, os.ErrPermission) {
			t.Fatalf("accepted %v: %v", mode, err)
		}
	}
	if err := os.Chmod(root, 0755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	if _, err := lockChannel(link); !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
}
