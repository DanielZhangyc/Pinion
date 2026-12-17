package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"pinion/internal/paths"
	"pinion/internal/wine"
)

func TestMandatoryDeltaRestart(t *testing.T) {
	// Go's temporary TLS trust pool is process-wide and can only be set once.
	if os.Getenv("PINION_TEST_DELTA_TLS") != "1" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestMandatoryDeltaRestart$", "-test.v")
		cmd.Env = append(os.Environ(), "PINION_TEST_DELTA_TLS=1", "GODEBUG=x509usefallbackroots=1")
		out, err := cmd.CombinedOutput()
		t.Logf("%s", out)
		if err != nil {
			t.Fatal(err)
		}
		return
	}

	ctx := wine.WithAppVersion(t.Context(), "0.4.0")
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	var stable atomic.Value
	var checks, fullGET, deltaGET atomic.Int32
	packages, newerPackages := t.TempDir(), t.TempDir()
	deltaFile := filepath.Join(t.TempDir(), "delta.tar.gz")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.URL.Path == "/pinion/channel/stable.json":
			checks.Add(1)
			if _, err := w.Write(stable.Load().([]byte)); err != nil {
				t.Error(err)
			}
		case req.URL.Path == "/pinion/runtimes/r3/"+wine.PackageArchiveName:
			fullGET.Add(1)
			http.ServeFile(w, req, filepath.Join(packages, wine.PackageArchiveName))
		case req.URL.Path == "/pinion/runtimes/r4/"+wine.PackageArchiveName:
			fullGET.Add(1)
			http.ServeFile(w, req, filepath.Join(newerPackages, wine.PackageArchiveName))
		case strings.HasPrefix(req.URL.Path, "/pinion/runtimes/r3/delta-from-r2-"):
			deltaGET.Add(1)
			if req.Header.Get("Range") == "" {
				data, err := os.ReadFile(deltaFile)
				if err != nil {
					t.Error(err)
					return
				}
				w.Header().Set("Content-Length", fmt.Sprint(len(data)))
				if _, err := w.Write(data[:7]); err != nil {
					t.Error(err)
				}
				return
			}
			if req.Header.Get("Range") != "bytes=7-" {
				t.Error(req.Header.Get("Range"))
			}
			http.ServeFile(w, req, deltaFile)
		default:
			t.Error(req.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	x509.SetFallbackRoots(roots)
	wine.TrustedRuntimeHost = strings.TrimPrefix(server.URL, "https://")
	wine.TrustedChannelURL = server.URL + "/pinion/channel/stable.json"
	wine.TrustedChannelPublicKeys = map[string]ed25519.PublicKey{"test": pub}

	shared := make([]byte, 32<<10)
	if _, err := rand.Read(shared); err != nil {
		t.Fatal(err)
	}
	build := func(id, dir string) (wine.PackageDescriptor, wine.Runtime) {
		t.Helper()
		src := t.TempDir()
		writeSetupRuntime(t, src, id)
		if err := os.WriteFile(filepath.Join(src, id, "shared"), shared, 0600); err != nil {
			t.Fatal(err)
		}
		d, err := wine.PackageRuntime(ctx, filepath.Join(src, id), dir, server.URL+"/pinion/runtimes/"+id+"/"+wine.PackageArchiveName)
		if err != nil {
			t.Fatal(err)
		}
		rt, err := wine.Provision(ctx, wine.ProvisionOptions{InstallRoot: filepath.Join(t.TempDir(), "Runtime"), ResourcesDir: dir}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return d, rt
	}
	base, light := t.TempDir(), t.TempDir()
	_, from := build("r2", base)
	d, to := build("r3", packages)
	newer, _ := build("r4", newerPackages)
	delta, err := wine.BuildDelta(ctx, from.Root, to.Root, d, deltaFile)
	if err != nil || delta == nil {
		t.Fatal(delta, err)
	}
	descriptor, err := os.ReadFile(filepath.Join(packages, wine.PackageDescriptorName))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(light, wine.PackageDescriptorName), descriptor, 0600); err != nil {
		t.Fatal(err)
	}
	release := func(d wine.PackageDescriptor, deltas ...wine.ChannelDelta) wine.ChannelRelease {
		return wine.ChannelRelease{
			ID: d.ID, MinAppVersion: "0.4.0", MaxAppVersion: new(""),
			Archive: d.Archive, Size: d.Size, SHA256: d.SHA256, UnpackedSize: d.UnpackedSize,
			ManifestSHA256: d.ManifestSHA256, URL: d.URL, Deltas: deltas,
		}
	}
	sign := func(sequence uint64, corrupt bool, extra ...wine.ChannelRelease) []byte {
		t.Helper()
		releases := append(extra, release(d, *delta))
		body, err := json.Marshal(wine.ChannelPayload{Schema: 1, Channel: "stable", Sequence: sequence, PublishedAt: "2026-12-17T12:00:00Z", Releases: releases})
		if err != nil {
			t.Fatal(err)
		}
		sig := ed25519.Sign(key, append([]byte("pinion-runtime-channel-v1\n"), body...))
		if corrupt {
			sig[0] ^= 1
		}
		raw, err := json.Marshal(map[string]any{"schema": 1, "keyId": "test", "payload": body, "signature": sig})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	for _, mode := range []string{
		"badSignature", "rollback", "resume", "fullMarker", "nearFull", "unrelated", "otherManifest", "empty", "first", "offline", "ready", "legacy",
		"pinnedBadSignature", "pinnedRollback", "pinnedFull", "latest",
	} {
		t.Run(mode, func(t *testing.T) {
			data := t.TempDir()
			t.Setenv(paths.DataRootEnvironment, data)
			root := filepath.Join(data, "Runtime")
			part := filepath.Join(root, ".downloads", delta.SHA256+".tar.gz.part")
			if _, err := wine.Provision(ctx, wine.ProvisionOptions{ResourcesDir: base}, nil); err != nil {
				t.Fatal(err)
			}
			stable.Store(sign(2, false))
			if mode != "first" {
				setup := runtimeSetup{version: "0.4.0"}
				opts := wine.ProvisionOptions{ResourcesDir: light}
				if err := setup.mandatoryTarget(ctx, &opts); err != nil || opts.RemoteTarget == nil {
					t.Fatal(opts, err)
				}
				run, cancel := context.WithCancel(ctx)
				_, err := wine.Provision(run, opts, func(p wine.ProvisionProgress) {
					if p.Stage == "downloading" && p.Completed == 7 {
						cancel()
					}
				})
				cancel()
				if !errors.Is(err, context.Canceled) {
					t.Fatal("failed to interrupt delta", err)
				}
				if info, err := os.Stat(part); err != nil || info.Size() != 7 {
					t.Fatal(info, err)
				}
				switch mode {
				case "pinnedBadSignature", "pinnedRollback", "pinnedFull", "latest":
					// Refresh the watermark while the same window still owns the r3 transfer.
					stable.Store(sign(3, false, release(newer)))
					pinned := opts.RemoteTarget
					if err := setup.mandatoryTarget(ctx, &opts); err != nil || opts.RemoteTarget != pinned || pinned.ID() != d.ID {
						t.Fatal("changed pinned target after r4 was published", opts, err)
					}
				}
			}
			dir := light
			var err error
			switch mode {
			case "fullMarker", "pinnedFull":
				err = os.WriteFile(filepath.Join(root, ".full-"+d.SHA256), nil, 0600)
			case "nearFull":
				full, readErr := os.ReadFile(filepath.Join(packages, d.Archive))
				if readErr != nil {
					t.Fatal(readErr)
				}
				err = os.WriteFile(filepath.Join(root, ".downloads", d.SHA256+".tar.gz.part"), full[:len(full)-1], 0600)
			case "unrelated", "legacy":
				err = os.Rename(part, filepath.Join(root, ".downloads", strings.Repeat("f", 64)+".tar.gz.part"))
				if mode == "legacy" && err == nil {
					if err := os.Symlink("r2", filepath.Join(root, "old")); err != nil {
						t.Fatal(err)
					}
					if err := os.Remove(filepath.Join(root, "current")); err != nil {
						t.Fatal(err)
					}
					err = os.Symlink("old", filepath.Join(root, "current"))
				}
			case "otherManifest":
				path := filepath.Join(root, "r2", "runtime.json")
				manifest, readErr := os.ReadFile(path)
				if readErr != nil {
					t.Fatal(readErr)
				}
				err = os.WriteFile(path, append(manifest, '\n'), 0600)
			case "empty":
				err = os.Truncate(part, 0)
			case "offline":
				dir = packages
			case "ready":
				_, err = wine.Provision(ctx, wine.ProvisionOptions{ResourcesDir: packages}, nil)
			}
			if err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "rollback":
				stable.Store(sign(1, false))
			case "pinnedRollback":
				stable.Store(sign(2, false))
			case "resume", "latest":
				// Keep serving the last accepted channel.
			default:
				stable.Store(sign(4, true))
			}
			checks.Store(0)
			fullGET.Store(0)
			deltaGET.Store(0)
			restarted := runtimeSetup{version: "0.4.0"}
			opts := wine.ProvisionOptions{ResourcesDir: dir}
			err = restarted.mandatoryTarget(ctx, &opts)
			var rt wine.Runtime
			if err == nil {
				rt, err = wine.Provision(ctx, opts, nil)
			}
			t.Logf("channel=%d full=%d delta=%d result=%s err=%v", checks.Load(), fullGET.Load(), deltaGET.Load(), rt.ID(), err)
			switch mode {
			case "badSignature", "rollback", "pinnedBadSignature", "pinnedRollback":
				rollback := mode == "rollback" || mode == "pinnedRollback"
				if opts.ChannelError == nil || !errors.Is(err, opts.ChannelError) || rollback && !errors.Is(err, wine.ErrChannelRollback) {
					t.Fatalf("lost channel error %v, got %v", opts.ChannelError, err)
				}
				if checks.Load() != 1 || fullGET.Load() != 0 || deltaGET.Load() != 0 {
					t.Fatal("failed channel check replaced an interrupted delta")
				}
				if current, err := wine.Discover(ctx); err != nil || current.ID() != from.ID() {
					t.Fatal(current, err)
				}
				if info, err := os.Stat(part); err != nil || info.Size() != 7 {
					t.Fatal(info, err)
				}
				return
			case "latest":
				if err != nil || rt.ID() != newer.ID || checks.Load() != 1 || fullGET.Load() != 1 || deltaGET.Load() != 0 {
					t.Fatal("fresh selection did not install the highest compatible release", rt, err)
				}
				return
			case "resume":
				if checks.Load() != 1 || deltaGET.Load() != 1 || fullGET.Load() != 0 {
					t.Fatal("expected one Range request for the delta")
				}
			case "offline", "ready":
				if checks.Load() != 0 || fullGET.Load() != 0 || deltaGET.Load() != 0 {
					t.Fatal("unexpected network access")
				}
			default:
				if checks.Load() != 1 || fullGET.Load() != 1 || deltaGET.Load() != 0 {
					t.Fatal("expected baseline fallback")
				}
			}
			if err != nil || rt.ID() != d.ID {
				t.Fatal(rt, err)
			}
		})
	}
}
