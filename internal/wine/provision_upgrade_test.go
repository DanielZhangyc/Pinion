package wine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func buildUpgradePackage(t *testing.T, id string) (string, PackageDescriptor) {
	t.Helper()
	sourceRoot := t.TempDir()
	newSource := writeFakeRuntime(t, sourceRoot, id, true)
	for _, rel := range []string{
		"share/wine/mono/wine-mono.msi",
		"share/wine/gecko/wine-gecko.msi",
		"lib/gstreamer-1.0/libgstcoreelements.dylib",
		"lib/gstreamer-deps/libgstreamer-1.0.0.dylib",
	} {
		full := filepath.Join(newSource, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("stub-"+rel), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	resources := filepath.Join(t.TempDir(), "Resources", "runtime")
	desc, err := PackageRuntime(t.Context(), newSource, resources, "")
	if err != nil {
		t.Fatal(err)
	}
	return resources, desc
}

func TestSignedCurrentUpgradeAndRecovery(t *testing.T) {
	key := testChannel(t)
	ctx := WithAppVersion(t.Context(), "0.4.0")
	next := WithAppVersion(t.Context(), "0.5.0")
	res3, d3 := buildUpgradePackage(t, "finewine-26.3-3.3.0-r3")
	res4, d4 := buildUpgradePackage(t, "finewine-26.3-3.3.0-r4")
	release := func(d PackageDescriptor) ChannelRelease {
		r := testRelease(d.ID)
		r.Deltas = nil
		r.Size, r.SHA256, r.ManifestSHA256, r.UnpackedSize = d.Size, d.SHA256, d.ManifestSHA256, d.UnpackedSize
		return r
	}
	r3, r4 := release(d3), release(d4)
	r3.MaxAppVersion = new("0.4.0")
	r4.MinAppVersion = "0.5.0"
	for _, scenario := range []string{"offline", "signed", "manifest"} {
		t.Run(scenario, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "Runtime")
			t.Setenv("PINION_DATA_ROOT", filepath.Dir(root))
			p, err := acceptChannel(ctx, root, testEnvelope(t, key, 1, r3, r4))
			if err != nil {
				t.Fatal(err)
			}
			cache := func(resources string, d PackageDescriptor) {
				t.Helper()
				data, err := os.ReadFile(filepath.Join(resources, d.Archive))
				if err != nil {
					t.Fatal(err)
				}
				dir := filepath.Join(root, ".downloads")
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, d.SHA256+".tar.gz.part"), data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			cache(res3, d3)
			opts := ProvisionOptions{InstallRoot: root, RemoteTarget: p.selectTarget("v0.4.0", PackageDescriptor{})}
			rt, err := Provision(ctx, opts, nil)
			if err != nil || rt.ID() != r3.ID {
				t.Fatal(rt, err)
			}
			path := filepath.Join(rt.Root, "runtime.json")
			original, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if scenario == "manifest" {
				receipt := filepath.Join(root, ".compat", r3.ID+".json")
				if err := os.Chmod(receipt, 0644); err != nil {
					t.Fatal(err)
				}
				if _, err := Provision(ctx, opts, nil); !errors.Is(err, os.ErrPermission) || errors.Is(err, ErrRuntimeDamaged) {
					t.Fatalf("receipt permissions: %v", err)
				}
				if err := os.Chmod(receipt, 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, append(original, '\n'), 0644); err != nil {
					t.Fatal(err)
				}
				_, err := Provision(ctx, opts, nil)
				var damage *RuntimeDamageError
				if !errors.As(err, &damage) || damage.Kind != DamageCurrent || damage.TargetID != r3.ID {
					t.Fatalf("expected S6: %v", err)
				}
				cache(res3, d3)
				opts.LockIdleGames = func(context.Context) (func() error, error) { return func() error { return nil }, nil }
				got, err := ResetAndProvision(ctx, opts, damage, nil)
				if err != nil || got.ID() != r3.ID {
					t.Fatal(got, err)
				}
				moved, err := filepath.Glob(filepath.Join(root, ".damaged-*-"+r3.ID))
				if err != nil || len(moved) != 1 || prefixFile(t, moved[0], "runtime.json") != string(original)+"\n" || prefixFile(t, got.Root, "runtime.json") != string(original) {
					t.Fatal(moved, err)
				}
				if err := os.WriteFile(receipt, []byte("{}"), 0600); err != nil {
					t.Fatal(err)
				}
				if _, err := Provision(ctx, opts, nil); !errors.Is(err, errInvalidChannel) || errors.Is(err, ErrRuntimeDamaged) {
					t.Fatalf("invalid receipt: %v", err)
				}
				return
			}
			if _, err := Discover(next); !errors.Is(err, ErrRuntimeIncompatible) {
				t.Fatal(err)
			}
			if _, err := Provision(next, opts, nil); !errors.Is(err, ErrRuntimeIncompatible) {
				t.Fatal(err)
			}
			opts.RemoteTarget = nil
			opts.ResourcesDir = res4
			if scenario == "signed" {
				cache(res4, d4)
				opts.RemoteTarget = p.selectTarget("v0.5.0", PackageDescriptor{})
			}
			lock, err := lockInstall(root)
			if err != nil {
				t.Fatal(err)
			}
			_, err = Provision(next, opts, nil)
			if closeErr := lock.Close(); closeErr != nil {
				t.Fatal(closeErr)
			}
			if !errors.Is(err, ErrProvisionBusy) {
				t.Errorf("before install lock: %v", err)
			}
			got, err := Provision(next, opts, nil)
			if err != nil || got.ID() != r4.ID {
				t.Fatalf("under install lock: %v %v", got, err)
			}
			if active, err := Discover(next); err != nil || active.ID() != r4.ID {
				t.Fatal(active, err)
			}
			if prefixFile(t, rt.Root, "runtime.json") != string(original) {
				t.Fatal("old runtime changed")
			}
		})
	}
}

func TestProvisionUpgradesOlderBundledRuntime(t *testing.T) {
	ctx := WithAppVersion(context.Background(), "0.4.0")
	resources, desc := buildUpgradePackage(t, "finewine-26.3-3.2.0-r1")
	if desc.ID != "finewine-26.3-3.2.0-r1" {
		t.Fatalf("packaged ID = %q, want finewine-26.3-3.2.0-r1", desc.ID)
	}
	t.Run("reset", func(t *testing.T) { testDamageReset(t, resources, desc) })

	t.Run("withdraw before activation", func(t *testing.T) {
		key := testChannel(t)
		root := filepath.Join(t.TempDir(), "Runtime")
		r := testRelease(desc.ID)
		r.Deltas = nil
		r.Size, r.SHA256, r.ManifestSHA256, r.UnpackedSize = desc.Size, desc.SHA256, desc.ManifestSHA256, desc.UnpackedSize
		p, err := acceptChannel(ctx, root, testEnvelope(t, key, 1, r))
		if err != nil {
			t.Fatal(err)
		}
		opts := ProvisionOptions{InstallRoot: root, ResourcesDir: t.TempDir(), RemoteTarget: p.selectTarget("v0.4.0", PackageDescriptor{})}
		if err := os.WriteFile(filepath.Join(opts.ResourcesDir, desc.Archive), []byte("must not read bundled package"), 0600); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(resources, desc.Archive))
		if err != nil {
			t.Fatal(err)
		}
		parts := filepath.Join(root, ".downloads")
		if err := os.Mkdir(parts, 0700); err != nil {
			t.Fatal(err)
		}
		part := filepath.Join(parts, desc.SHA256+".tar.gz.part")
		if err := os.WriteFile(part, data, 0600); err != nil {
			t.Fatal(err)
		}
		withdrawn := false
		_, err = Provision(ctx, opts, func(progress ProvisionProgress) {
			if !withdrawn && progress.Stage == "extracting" && progress.Completed == progress.Total {
				if _, err := acceptChannel(ctx, root, testEnvelope(t, key, 2)); err != nil {
					t.Fatal(err)
				}
				withdrawn = true
			}
		})
		if !withdrawn || !errors.Is(err, ErrReleaseWithdrawn) {
			t.Fatalf("withdrawal: %v", err)
		}
		for _, name := range []string{"current", desc.ID} {
			if _, err := os.Lstat(filepath.Join(root, name)); !errors.Is(err, os.ErrNotExist) {
				t.Fatal(name, err)
			}
		}
		if _, err := Provision(ctx, opts, nil); !errors.Is(err, ErrReleaseWithdrawn) {
			t.Fatal(err)
		}
		light := ProvisionOptions{InstallRoot: root, ResourcesDir: t.TempDir()}
		raw, err := json.Marshal(r.Descriptor())
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(light.ResourcesDir, PackageDescriptorName), raw, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Provision(ctx, light, nil); !errors.Is(err, ErrReleaseWithdrawn) {
			t.Fatalf("cached baseline revived: %v", err)
		}
		offlineRoot := filepath.Join(t.TempDir(), "Runtime")
		if _, err := acceptChannel(ctx, offlineRoot, testEnvelope(t, key, 2)); err != nil {
			t.Fatal(err)
		}
		if _, err := Provision(ctx, ProvisionOptions{InstallRoot: offlineRoot, ResourcesDir: resources}, nil); err != nil {
			t.Fatalf("offline install: %v", err)
		}
		light.InstallRoot = offlineRoot
		if rt, err := Provision(ctx, light, nil); err != nil || rt.ID() != r.ID {
			t.Fatalf("offline ready: %v %v", rt, err)
		}
		if err := os.Remove(filepath.Join(offlineRoot, "current")); err != nil {
			t.Fatal(err)
		}
		if _, err := Provision(ctx, light, nil); !errors.Is(err, ErrReleaseWithdrawn) {
			t.Fatalf("unpublished version revived: %v", err)
		}
		light.InstallRoot = filepath.Join(t.TempDir(), "Runtime")
		if err := os.MkdirAll(filepath.Join(light.InstallRoot, ".downloads"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(light.InstallRoot, ".downloads", filepath.Base(part)), data, 0600); err != nil {
			t.Fatal(err)
		}
		_, err = Provision(ctx, light, func(p ProvisionProgress) {
			if p.Stage == "extracting" && p.Completed == 0 {
				if _, err := acceptChannel(ctx, light.InstallRoot, testEnvelope(t, key, 2)); err != nil {
					t.Fatal(err)
				}
			}
		})
		if !errors.Is(err, ErrReleaseWithdrawn) {
			t.Fatalf("baseline withdrawal at commit: %v", err)
		}
		if _, err := acceptChannel(ctx, root, testEnvelope(t, key, 3, r)); err != nil {
			t.Fatal(err)
		}
		if rt, err := Provision(ctx, opts, nil); err != nil || rt.ID() != r.ID {
			t.Fatal(rt, err)
		}
		t.Setenv("PINION_DATA_ROOT", filepath.Dir(root))
		t.Setenv(AutomationRuntimeEnvironment, "")
		old := WithAppVersion(ctx, "0.3.2")
		if _, err := Discover(old); !errors.Is(err, ErrRuntimeIncompatible) {
			t.Fatalf("launch: %v", err)
		}
		if _, err := Provision(old, opts, nil); !errors.Is(err, ErrRuntimeIncompatible) {
			t.Fatalf("reuse: %v", err)
		}
		if _, err := DiscoverAutomation(old); !errors.Is(err, ErrAutomationRuntimeUnavailable) {
			t.Fatalf("automation: %v", err)
		}
		if rt, err := DiscoverAutomation(ctx); err != nil || rt.ID() != r.ID {
			t.Fatal(rt, err)
		}
		if err := os.Remove(filepath.Join(root, "current")); err != nil {
			t.Fatal(err)
		}
		if _, err := DiscoverAutomation(old); !errors.Is(err, ErrAutomationRuntimeUnavailable) {
			t.Fatalf("sibling: %v", err)
		}
		if _, err := Provision(old, ProvisionOptions{InstallRoot: root, ResourcesDir: resources}, nil); !errors.Is(err, ErrRuntimeIncompatible) {
			t.Fatalf("reactivation bypassed credential: %v", err)
		}
		if err := os.Symlink(r.ID, filepath.Join(root, "current")); err != nil {
			t.Fatal(err)
		}
		if _, err := acceptChannel(ctx, root, testEnvelope(t, key, 4)); err != nil {
			t.Fatal(err)
		}
		if _, err := Discover(old); !errors.Is(err, ErrRuntimeIncompatible) {
			t.Fatalf("receipt after withdrawal: %v", err)
		}
		if err := os.WriteFile(filepath.Join(root, channelStateName), []byte("broken"), 0600); err != nil {
			t.Fatal(err)
		}
		opts.RemoteTarget = nil
		if rt, err := Provision(ctx, opts, nil); err != nil || rt.ID() != r.ID {
			t.Fatal(rt, err)
		}
	})
	// Simulate an existing 0.1.x user with finewine-26.3-1.2.5-r3 (no IPC) as current.
	installRoot := filepath.Join(t.TempDir(), "Runtime")
	oldDir := writeFakeRuntime(t, installRoot, "finewine-26.3-1.2.5-r3", false)
	if err := os.Chmod(installRoot, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("finewine-26.3-1.2.5-r3", filepath.Join(installRoot, "current")); err != nil {
		t.Fatal(err)
	}

	// Provision upgrades current to finewine-26.3-3.2.0-r1 and preserves the old version directory.
	stages := make(map[string]bool)
	got, err := Provision(ctx, ProvisionOptions{
		InstallRoot:  installRoot,
		ResourcesDir: resources,
	}, func(p ProvisionProgress) {
		stages[p.Stage] = true
	})
	if err != nil {
		t.Fatalf("Provision upgrade failed: %v", err)
	}
	if got.ID() != "finewine-26.3-3.2.0-r1" {
		t.Fatalf("upgraded runtime ID = %q, want finewine-26.3-3.2.0-r1", got.ID())
	}
	if !stages["extracting"] || !stages["ready"] {
		t.Fatalf("expected extracting and ready stages, got %v", stages)
	}
	if ok, err := got.SupportsAutomationIPC(); err != nil || !ok {
		t.Fatalf("upgraded runtime SupportsAutomationIPC = (%v, %v), want (true, nil)", ok, err)
	}
	if _, err := os.Stat(oldDir); err != nil {
		t.Fatalf("previous runtime directory should be preserved on disk: %v", err)
	}

	// DiscoverAutomation now immediately finds the upgraded runtime via current.
	autoRT, err := discoverAutomationIn(ctx, installRoot)
	if err != nil || autoRT.ID() != "finewine-26.3-3.2.0-r1" {
		t.Fatalf("discoverAutomationIn() = (%q, %v), want finewine-26.3-3.2.0-r1", autoRT.ID(), err)
	}

	// Re-running Provision on the same version reuses immediately without extracting again.
	stages2 := make(map[string]bool)
	reused, err := Provision(ctx, ProvisionOptions{
		InstallRoot:  installRoot,
		ResourcesDir: resources,
	}, func(p ProvisionProgress) {
		stages2[p.Stage] = true
	})
	if err != nil || reused.ID() != "finewine-26.3-3.2.0-r1" {
		t.Fatalf("second Provision = (%q, %v), want finewine-26.3-3.2.0-r1", reused.ID(), err)
	}
	if stages2["extracting"] {
		t.Fatalf("re-running Provision on current version should not re-extract: %v", stages2)
	}

	// Missing ResourcesDir still reuses an already valid current runtime.
	noRes, err := Provision(ctx, ProvisionOptions{
		InstallRoot:  installRoot,
		ResourcesDir: filepath.Join(t.TempDir(), "missing"),
	}, nil)
	if err != nil || noRes.ID() != "finewine-26.3-3.2.0-r1" {
		t.Fatalf("Provision with missing resources = (%q, %v), want reuse", noRes.ID(), err)
	}

	for _, tc := range []struct{ name, id, target string }{
		{"reuse backup", desc.ID, ".install-backup"},
		{"reuse numeric", desc.ID, ".activate-123"},
		{"reuse payload", desc.ID, ".install-123/payload"},
		{"reuse via activation link", desc.ID, ".activate-123/current"},
		{"reuse via payload link", desc.ID, ".install-123/payload/current"},
		{"upgrade numeric", "finewine-26.3-1.2.5-r3", ".install-123"},
		{"upgrade payload", "finewine-26.3-1.2.5-r3", ".install-123/payload"},
	} {
		t.Run("stage cleanup/"+tc.name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "Runtime")
			if err := os.MkdirAll(filepath.Join(root, ".downloads"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, ".install.lock"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			previous := filepath.Join(root, tc.target)
			if err := os.MkdirAll(filepath.Dir(previous), 0700); err != nil {
				t.Fatal(err)
			}
			existing := writeFakeRuntime(t, root, tc.id, true)
			if err := os.Chmod(existing, 0700); err != nil {
				t.Fatal(err)
			}
			target := tc.target
			if filepath.Base(previous) == "current" {
				if err := os.Symlink(existing, previous); err != nil {
					t.Fatal(err)
				}
				target = "alias"
				if err := os.Symlink(tc.target, filepath.Join(root, target)); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Rename(existing, previous); err != nil {
				t.Fatal(err)
			}
			current := filepath.Join(root, "current")
			if err := os.Symlink(target, current); err != nil {
				t.Fatal(err)
			}
			keep := []string{
				".install-archive/payload/keep", ".activate-backup/keep", ".install-456/keep",
				".downloads/" + strings.Repeat("a", 64) + ".tar.gz.part",
			}
			for _, name := range keep {
				if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, name), []byte("keep"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			install, err := os.MkdirTemp(root, ".install-*")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(install, "payload"), 0700); err != nil {
				t.Fatal(err)
			}
			activate, err := os.MkdirTemp(root, ".activate-*")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(desc.ID, filepath.Join(activate, "current")); err != nil {
				t.Fatal(err)
			}

			got, err := Provision(ctx, ProvisionOptions{InstallRoot: root, ResourcesDir: resources}, nil)
			if err != nil || got.ID() != desc.ID {
				t.Errorf("Provision = (%q, %v), want %q", got.ID(), err, desc.ID)
			}
			if active, err := Open(ctx, current); err != nil || active.ID() != desc.ID {
				t.Errorf("current = (%q, %v), want %q", active.ID(), err, desc.ID)
			}
			if old, err := Open(ctx, previous); err != nil || old.ID() != tc.id {
				t.Errorf("previous = (%q, %v), want %q", old.ID(), err, tc.id)
			}
			for _, dir := range []string{install, activate} {
				if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("stage %q not reclaimed: %v", dir, err)
				}
			}
			for _, name := range keep {
				if data, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(data) != "keep" {
					t.Errorf("unrelated %q = (%q, %v)", name, data, err)
				}
			}
		})
	}

	t.Run("unsafe root", func(t *testing.T) {
		root := t.TempDir()
		backup := filepath.Join(root, ".install-backup")
		if err := os.Mkdir(backup, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(root, 0775); err != nil {
			t.Fatal(err)
		}
		if _, err := Provision(ctx, ProvisionOptions{InstallRoot: root, ResourcesDir: resources}, nil); !errors.Is(err, os.ErrPermission) {
			t.Errorf("unsafe root: %v", err)
		}
		if _, err := os.Stat(backup); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("cached archive and commit", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "Runtime")
		downloads := filepath.Join(root, ".downloads")
		if err := os.MkdirAll(downloads, 0700); err != nil {
			t.Fatal(err)
		}
		pinned := desc
		testChannel(t)
		pinned.URL = "https://" + TrustedRuntimeHost + "/pinion/runtimes/" + pinned.ID + "/" + pinned.Archive
		data, err := json.Marshal(pinned)
		if err != nil {
			t.Fatal(err)
		}
		opts := ProvisionOptions{InstallRoot: root, ResourcesDir: t.TempDir()}
		if err := os.WriteFile(filepath.Join(opts.ResourcesDir, PackageDescriptorName), data, 0600); err != nil {
			t.Fatal(err)
		}
		part := filepath.Join(downloads, pinned.SHA256+".tar.gz.part")
		archive, err := os.ReadFile(filepath.Join(resources, pinned.Archive))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(part, make([]byte, len(archive)), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Provision(ctx, opts, nil); err == nil {
			t.Fatal("accepted corrupt cache")
		}
		if _, err := os.Stat(part); !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		for _, stage := range []string{"verifying", "ready"} {
			t.Run(stage, func(t *testing.T) {
				root := filepath.Join(t.TempDir(), "Runtime")
				dir := filepath.Join(root, ".downloads")
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
				path := filepath.Join(dir, filepath.Base(part))
				body := archive
				if stage == "verifying" {
					body = make([]byte, len(body))
				}
				if err := os.WriteFile(path, body, 0600); err != nil {
					t.Fatal(err)
				}
				local := opts
				local.InstallRoot = root
				rt, err := Provision(ctx, local, func(p ProvisionProgress) {
					if p.Stage == stage && (stage == "ready" || p.Completed == 0) {
						if err := os.Rename(path, path+".old"); err != nil {
							t.Fatal(err)
						}
						if err := os.WriteFile(path, []byte("replacement"), 0600); err != nil {
							t.Fatal(err)
						}
					}
				})
				if err == nil || (stage == "ready") != (rt.ID() == desc.ID) {
					t.Errorf("unexpected result %v %v", rt, err)
				}
				if prefixFile(t, dir, filepath.Base(part)) != "replacement" {
					t.Fatal("replacement lost")
				}
			})
		}
		if err := os.WriteFile(part, archive, 0600); err != nil {
			t.Fatal(err)
		}
		cancelled, cancel := context.WithCancel(ctx)
		defer cancel()
		if _, err := Provision(cancelled, opts, func(p ProvisionProgress) {
			if p.Stage == "verifying" {
				cancel()
			}
		}); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if _, err := os.Stat(part); err != nil {
			t.Fatal(err)
		}
		rt, err := Provision(ctx, opts, func(p ProvisionProgress) {
			if p.Stage == "ready" {
				if err := os.Remove(part); err != nil {
					t.Fatal(err)
				}
			}
		})
		if !errors.Is(err, os.ErrNotExist) || rt.ID() != desc.ID {
			t.Fatalf("cleanup failure: %v %v", rt, err)
		}
		if active, err := Open(ctx, filepath.Join(root, "current")); err != nil || active.ID() != desc.ID {
			t.Fatalf("current after cleanup: %v %v", active, err)
		}
		if err := os.WriteFile(part, archive, 0600); err != nil {
			t.Fatal(err)
		}
		other := filepath.Join(downloads, "other.tar.gz.part")
		if err := os.WriteFile(other, []byte("paused"), 0600); err != nil {
			t.Fatal(err)
		}
		stale := []string{filepath.Join(root, ".install-123"), filepath.Join(root, ".activate-123")}
		for _, path := range stale {
			if err := os.Mkdir(path, 0700); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := Provision(ctx, opts, nil); err != nil {
			t.Fatal(err)
		}
		for _, path := range append(stale, part) {
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("not reclaimed %s: %v", path, err)
			}
		}
		if prefixFile(t, downloads, filepath.Base(other)) != "paused" {
			t.Fatal("other download lost")
		}
	})
	t.Run("physical current", func(t *testing.T) {
		root := t.TempDir()
		if err := os.Chmod(root, 0700); err != nil {
			t.Fatal(err)
		}
		old := writeFakeRuntime(t, root, "finewine-26.3-1.2.5-r3", false)
		if err := os.Rename(old, filepath.Join(root, "current")); err != nil {
			t.Fatal(err)
		}
		opts := ProvisionOptions{InstallRoot: root, ResourcesDir: resources}
		if _, err := Provision(ctx, opts, nil); err != ErrProvisionBusy {
			t.Fatal(err)
		}
		opts.LockIdleGames = func(context.Context) (func() error, error) { return func() error { return nil }, nil }
		if err := os.Mkdir(old, 0700); err != nil {
			t.Fatal(err)
		}
		if _, err := Provision(ctx, opts, nil); !errors.Is(err, os.ErrExist) {
			t.Fatal(err)
		}
		if err := os.Remove(old); err != nil {
			t.Fatal(err)
		}
		rt, err := Provision(ctx, opts, nil)
		if err != nil || rt.ID() != desc.ID {
			t.Fatalf("upgrade: %v %v", rt, err)
		}
		if _, err := Open(ctx, old); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("interrupted move", func(t *testing.T) {
		root := t.TempDir()
		if err := os.Chmod(root, 0700); err != nil {
			t.Fatal(err)
		}
		old := writeFakeRuntime(t, root, "r1", false)
		if err := os.Symlink(filepath.Base(old), filepath.Join(root, ".migrate-current")); err != nil {
			t.Fatal(err)
		}
		rt, err := Provision(ctx, ProvisionOptions{InstallRoot: root, ResourcesDir: t.TempDir(), LockIdleGames: func(context.Context) (func() error, error) { return func() error { return nil }, nil }}, nil)
		if err != nil || rt.ID() != "r1" {
			t.Fatalf("recovery: %v %v", rt, err)
		}
	})
	// Provision never downgrades if a strictly newer runtime is active.
	writeFakeRuntime(t, installRoot, "finewine-26.3-3.2.0-r2", true)
	if _, err := activatePackage(installRoot, "finewine-26.3-3.2.0-r2"); err != nil {
		t.Fatal(err)
	}
	newer, err := Provision(ctx, ProvisionOptions{
		InstallRoot:  installRoot,
		ResourcesDir: resources,
	}, nil)
	if err != nil || newer.ID() != "finewine-26.3-3.2.0-r2" {
		t.Fatalf("Provision downgraded newer runtime: got (%q, %v), want finewine-26.3-3.2.0-r2", newer.ID(), err)
	}

	// A damaged existing current runtime is still rejected rather than overwritten.
	damage := filepath.Join(installRoot, "finewine-26.3-3.2.0-r2", "bin", "wine")
	if err := os.Chmod(damage, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Provision(ctx, ProvisionOptions{
		InstallRoot:  installRoot,
		ResourcesDir: resources,
	}, nil); err == nil {
		t.Fatal("damaged current runtime was unexpectedly accepted or overwritten")
	}
}
