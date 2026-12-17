package wine

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestInterruptedDeltaRecovery(t *testing.T) {
	key := testChannel(t)
	base, resources, d, full, archive, delta := deltaFixture(t)
	oldDescriptor, err := ReadPackageDescriptor(filepath.Join(base, PackageDescriptorName))
	if err != nil {
		t.Fatal(err)
	}
	release := func(d PackageDescriptor, deltas ...ChannelDelta) ChannelRelease {
		r := testRelease(d.ID)
		r.Size, r.SHA256, r.ManifestSHA256, r.UnpackedSize = d.Size, d.SHA256, d.ManifestSHA256, d.UnpackedSize
		r.Deltas = deltas
		return r
	}
	old := release(oldDescriptor)
	old.MaxAppVersion = new("0.4.0")
	target := release(d, *delta)
	fullData, err := os.ReadFile(filepath.Join(resources, d.Archive))
	if err != nil {
		t.Fatal(err)
	}

	for _, mode := range []string{"origin", "incompatible", "quarantined", "offline", "badOffline", "withdrawn", "activated"} {
		t.Run(mode, func(t *testing.T) {
			ctx := WithAppVersion(t.Context(), "0.4.0")
			root := filepath.Join(t.TempDir(), "Runtime")
			current := filepath.Join(root, "current")
			version := filepath.Join(root, d.ID)
			initial := ProvisionOptions{InstallRoot: root, ResourcesDir: base}
			source, err := Provision(ctx, initial, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := acceptChannel(ctx, root, testEnvelope(t, key, 1, old, target)); err != nil {
				t.Fatal(err)
			}
			state, _, err := readChannelState(root)
			if err != nil {
				t.Fatal(err)
			}
			if err := saveCompatibility(root, source.ID(), state); err != nil {
				t.Fatal(err)
			}
			stage, err := os.MkdirTemp(root, ".install-*")
			if err != nil {
				t.Fatal(err)
			}
			payload := filepath.Join(stage, "payload")
			if err := os.Mkdir(payload, 0700); err != nil {
				t.Fatal(err)
			}
			file, err := os.Open(archive)
			if err != nil {
				t.Fatal(err)
			}
			_, err = rebuildPackage(ctx, file, payload, d, source.Root, delta, func(string, int64, int64) {})
			if err := errors.Join(err, file.Close()); err != nil {
				t.Fatal(err)
			}
			if err := saveCompatibility(root, d.ID, state); err != nil {
				t.Fatal(err)
			}
			if mode == "origin" {
				// Interrupt publication before the origin rename.
				raw, err := json.Marshal(delta)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(stage, "origin"), raw, 0600); err != nil {
					t.Fatal(err)
				}
				if got, err := Provision(ctx, initial, nil); err != nil || got != source {
					t.Fatal(got, err)
				}
				if _, err := os.Lstat(stage); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("interrupted stage with payload and origin retained: %v", err)
				}
				return
			}
			// Interrupt publication after the payload rename but before current is switched.
			if err := publishPayload(payload, version, delta); err != nil {
				t.Fatal(err)
			}
			before, err := os.Stat(version)
			if err != nil {
				t.Fatal(err)
			}
			var requests atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				requests.Add(1)
				if "https://example.com"+req.URL.Path != d.URL {
					t.Error(req.URL)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if _, err := w.Write(fullData); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			useTestServer(t, server)
			opts := ProvisionOptions{InstallRoot: root, ResourcesDir: t.TempDir()}
			descriptor := d
			switch mode {
			case "offline", "badOffline":
				descriptor.URL = ""
				data := fullData
				if mode == "badOffline" {
					data = data[:len(data)-1]
				}
				if err := os.WriteFile(filepath.Join(opts.ResourcesDir, d.Archive), data, 0600); err != nil {
					t.Fatal(err)
				}
			case "activated", "withdrawn":
				if mode == "activated" {
					if _, err := activatePackage(root, d.ID); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := acceptChannel(ctx, root, testEnvelope(t, key, 2, old)); err != nil {
					t.Fatal(err)
				}
			case "incompatible", "quarantined":
				if _, err := acceptChannel(ctx, root, testEnvelope(t, key, 2, old, release(d))); err != nil {
					t.Fatal(err)
				}
				if mode == "incompatible" {
					ctx = WithAppVersion(ctx, "0.5.0")
				} else if err := os.Remove(filepath.Join(source.Root, "bin/wine")); err != nil {
					t.Fatal(err)
				}
			}
			raw, err := json.Marshal(descriptor)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(opts.ResourcesDir, PackageDescriptorName), raw, 0600); err != nil {
				t.Fatal(err)
			}
			var fallback int
			var verifiedFull bool
			report := func(p ProvisionProgress) {
				if p.Stage == "fallback" {
					fallback++
				}
				if p.Stage == "verifying" && p.Total == d.Size {
					verifiedFull = true
				}
			}
			got, err := Provision(ctx, opts, report)
			if mode == "quarantined" {
				var damage *RuntimeDamageError
				if !errors.As(err, &damage) || damage.Kind != DamageCurrent || requests.Load() != 0 || fallback != 0 {
					t.Fatalf("S6 must wait for reset: %v, requests=%d, fallback=%d", err, requests.Load(), fallback)
				}
				opts.LockIdleGames = func(context.Context) (func() error, error) { return func() error { return nil }, nil }
				got, err = ResetAndProvision(ctx, opts, damage, report)
			}
			if mode == "badOffline" || mode == "withdrawn" {
				want := ErrReleaseWithdrawn
				if mode == "badOffline" {
					want = errPackageMismatch
				}
				if !errors.Is(err, want) || got.ID() != "" || requests.Load() != 0 || fallback != 0 {
					t.Fatalf("expected %v, got %v, requests=%d, fallback=%d", want, err, requests.Load(), fallback)
				}
				if link, err := os.Readlink(current); err != nil || link != old.ID {
					t.Fatal(link, err)
				}
				return
			}
			if err != nil || got.ID() != d.ID {
				t.Fatal(got, err)
			}
			want := 0
			if mode == "incompatible" || mode == "quarantined" {
				want = 1
			}
			if int(requests.Load()) != want || fallback != want || verifiedFull != (mode != "activated") {
				t.Fatalf("requests=%d fallback=%d verifiedFull=%v", requests.Load(), fallback, verifiedFull)
			}
			if mode == "activated" {
				if after, err := os.Stat(version); err != nil || !os.SameFile(before, after) {
					t.Fatal("active version replaced", err)
				}
			} else if _, err := os.Lstat(pendingPath(version)); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("pending origin retained", err)
			}
			if active, err := openManaged(ctx, root, "current"); err != nil || active.ID() != d.ID {
				t.Fatal(active, err)
			}
			compareTrees(t, full, got.Root)
		})
	}
}
