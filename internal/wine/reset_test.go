package wine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func testDamageReset(t *testing.T, resources string, d PackageDescriptor) {
	for _, kind := range []string{DamageCurrent, DamageVersion} {
		t.Run(kind, func(t *testing.T) {
			base := t.TempDir()
			t.Setenv("PINION_DATA_ROOT", base)
			root := filepath.Join(base, "Runtime")
			target := filepath.Join(root, d.ID)
			if err := os.MkdirAll(target, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(target, "keep"), []byte("keep"), 0600); err != nil {
				t.Fatal(err)
			}
			id := d.ID
			if kind == DamageVersion {
				id = "finewine-26.3-1.2.5-r3"
				writeFakeRuntime(t, root, id, false)
			}
			current := filepath.Join(root, "current")
			if err := os.Symlink(id, current); err != nil {
				t.Fatal(err)
			}
			game := filepath.Join(base, "game.lock")
			acquire := func(context.Context) (func() error, error) {
				lock, err := os.OpenFile(game, os.O_CREATE|os.O_RDWR, 0600)
				if err != nil {
					return nil, err
				}
				if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
					return nil, errors.Join(err, lock.Close())
				}
				return lock.Close, nil
			}
			opts := ProvisionOptions{InstallRoot: root, ResourcesDir: resources, LockIdleGames: acquire}
			ctx := t.Context()
			_, err := Provision(ctx, opts, nil)
			var damage *RuntimeDamageError
			if !errors.Is(err, ErrRuntimeDamaged) || !errors.As(err, &damage) || damage.Kind != kind || damage.TargetID != d.ID {
				t.Fatalf("damage %v %+v", err, damage)
			}
			check := func() {
				if prefixFile(t, target, "keep") != "keep" {
					t.Fatal("modified")
				}
				if got, err := os.Readlink(current); err != nil || got != id {
					t.Fatal("current", got, err)
				}
			}
			release, err := acquire(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := ResetAndProvision(ctx, opts, damage, nil); !errors.Is(err, syscall.EWOULDBLOCK) {
				t.Fatal(err)
			}
			check()
			if err := release(); err != nil {
				t.Fatal(err)
			}
			lock, err := lockInstall(root)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := ResetAndProvision(ctx, opts, damage, nil); !errors.Is(err, ErrProvisionBusy) {
				t.Fatal(err)
			}
			if _, err := RepairInstalledLaunchCache(ctx); !errors.Is(err, ErrProvisionBusy) {
				t.Fatal(err)
			}
			check()
			if err := lock.Close(); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(target, target+".old"); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(target, 0700); err != nil {
				t.Fatal(err)
			}
			if _, err := ResetAndProvision(ctx, opts, damage, nil); !errors.Is(err, ErrProvisionBusy) {
				t.Fatalf("stale %v", err)
			}
			if err := os.Remove(target); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(target+".old", target); err != nil {
				t.Fatal(err)
			}
			check()
			if err := os.Rename(current, current+".old"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(id, current); err != nil {
				t.Fatal(err)
			}
			if _, err := ResetAndProvision(ctx, opts, damage, nil); !errors.Is(err, ErrProvisionBusy) {
				t.Fatalf("replaced current: %v", err)
			}
			check()
			if err := os.Rename(current+".old", current); err != nil {
				t.Fatal(err)
			}
			key := testChannel(t)
			r := testRelease(d.ID)
			r.Deltas = nil
			r.Size, r.SHA256, r.ManifestSHA256, r.UnpackedSize = d.Size, d.SHA256, d.ManifestSHA256, d.UnpackedSize
			payload, err := acceptChannel(ctx, root, testEnvelope(t, key, 1, r))
			if err != nil {
				t.Fatal(err)
			}
			signed := opts
			signed.RemoteTarget = payload.selectTarget("v0.4.0", PackageDescriptor{})
			channel, err := lockChannel(root)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := ResetAndProvision(ctx, signed, damage, nil); !errors.Is(err, syscall.EWOULDBLOCK) {
				t.Fatal(err)
			}
			if err := channel.Close(); err != nil {
				t.Fatal(err)
			}
			check()
			if _, err := acceptChannel(ctx, root, testEnvelope(t, key, 2)); err != nil {
				t.Fatal(err)
			}
			if _, err := ResetAndProvision(ctx, signed, damage, nil); !errors.Is(err, ErrReleaseWithdrawn) {
				t.Fatal(err)
			}
			check()
			rt, err := ResetAndProvision(ctx, opts, damage, func(p ProvisionProgress) {
				if p.Stage != "checking" {
					return
				}
				release, err := acquire(ctx)
				if err != nil {
					t.Fatal(err)
				}
				lock, err := lockInstall(root)
				if err != nil {
					t.Fatal(err)
				}
				if err := errors.Join(release(), lock.Close()); err != nil {
					t.Fatal(err)
				}
			})
			if err != nil || rt.ID() != d.ID {
				t.Fatal(rt, err)
			}
			paths, err := filepath.Glob(filepath.Join(root, ".damaged-*-"+d.ID))
			if err != nil || len(paths) != 1 || prefixFile(t, paths[0], "keep") != "keep" {
				t.Fatal(paths, err)
			}
			info, err := os.Lstat(paths[0])
			if err != nil {
				t.Fatal(err)
			}
			stat := info.Sys().(*syscall.Stat_t)
			if stat.Ino != damage.Ino || int64(stat.Dev) != damage.Dev {
				t.Fatal("quarantine was not rename")
			}
		})
	}
	for _, link := range []string{"missing", "outside", "regular"} {
		t.Run(link, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "Runtime")
			if err := os.MkdirAll(filepath.Join(root, d.ID), 0700); err != nil {
				t.Fatal(err)
			}
			outside := writeFakeRuntime(t, t.TempDir(), "other", false)
			dest := "missing"
			if link == "regular" {
				dest = "notes"
				if err := os.WriteFile(filepath.Join(root, dest), []byte("keep"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if link == "outside" {
				dest = outside
			}
			if err := os.Symlink(dest, filepath.Join(root, "current")); err != nil {
				t.Fatal(err)
			}
			opts := ProvisionOptions{InstallRoot: root, ResourcesDir: resources, LockIdleGames: func(context.Context) (func() error, error) { return func() error { return nil }, nil }}
			_, err := Provision(t.Context(), opts, nil)
			var damage *RuntimeDamageError
			if !errors.As(err, &damage) || damage.TargetID != "current" {
				t.Fatal(err)
			}
			if _, err := ResetAndProvision(t.Context(), opts, damage, nil); err != nil {
				t.Fatal(err)
			}
			if _, err := Open(t.Context(), outside); err != nil {
				t.Fatal(err)
			}
			if link == "regular" && prefixFile(t, root, dest) != "keep" {
				t.Fatal("link target modified")
			}
		})
	}
}

func TestRuntimeDamageExcludesSystemFailures(t *testing.T) {
	info, err := os.Stat(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, reason := range []error{context.Canceled, context.DeadlineExceeded, syscall.EACCES, syscall.EIO, syscall.ENOSPC} {
		if err := damage(DamageCurrent, "current", info, info, reason); err != reason {
			t.Fatal(err)
		}
	}
}
