package wine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
)

var ErrRuntimeIncompatible = errors.New("incompatible FineWine runtime")

type appVersionKey struct{}

func WithAppVersion(ctx context.Context, version string) context.Context {
	return context.WithValue(ctx, appVersionKey{}, version)
}

func appVersion(ctx context.Context) string {
	v, _ := ctx.Value(appVersionKey{}).(string)
	return v
}

func saveCompatibility(root, id string, state channelState) error {
	dir := filepath.Join(root, ".compat")
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if _, err := privateDirectory(dir); err != nil {
		return err
	}
	return saveSignedFile(filepath.Join(dir, id+".json"), state)
}

func checkCompatibility(ctx context.Context, root string, rt Runtime) error {
	dir := filepath.Join(root, ".compat")
	if _, err := privateDirectory(dir); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	state, p, err := readSignedFile(filepath.Join(dir, rt.ID()+".json"))
	if err != nil {
		return err
	}
	// Validated legacy and offline installations predate signed receipts.
	if state.Sequence == 0 {
		return nil
	}
	v, err := stableVersion(appVersion(ctx))
	if err != nil {
		return ErrRuntimeIncompatible
	}
	for _, r := range p.Releases {
		if r.ID == rt.ID() && r.compatible(v) {
			return verifyFile(filepath.Join(rt.Root, "runtime.json"), r.ManifestSHA256, false)
		}
	}
	return ErrRuntimeIncompatible
}

func openManaged(ctx context.Context, root, name string) (Runtime, error) {
	rt, err := Open(ctx, filepath.Join(root, name))
	if err != nil {
		return Runtime{}, err
	}
	if err := checkCompatibility(ctx, root, rt); err != nil {
		return Runtime{}, err
	}
	return rt, nil
}
