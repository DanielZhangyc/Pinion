package wine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestProvisionUpgradesOlderBundledRuntime(t *testing.T) {
	ctx := context.Background()

	// Build a bundled package for finewine-26.3-3.2.0-r1 with 0013 IPC hooks.
	sourceRoot := t.TempDir()
	newSource := writeFakeRuntime(t, sourceRoot, "finewine-26.3-3.2.0-r1", true)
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
	desc, err := PackageRuntime(ctx, newSource, resources, "")
	if err != nil {
		t.Fatal(err)
	}
	if desc.ID != "finewine-26.3-3.2.0-r1" {
		t.Fatalf("packaged ID = %q, want finewine-26.3-3.2.0-r1", desc.ID)
	}

	// Simulate an existing 0.1.x user with finewine-26.3-1.2.5-r3 (no IPC) as current.
	installRoot := filepath.Join(t.TempDir(), "Runtime")
	oldDir := writeFakeRuntime(t, installRoot, "finewine-26.3-1.2.5-r3", false)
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

	// Provision never downgrades if a strictly newer runtime is active.
	writeFakeRuntime(t, installRoot, "finewine-26.3-3.2.0-r2", true)
	if err := activatePackage(installRoot, "finewine-26.3-3.2.0-r2"); err != nil {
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
