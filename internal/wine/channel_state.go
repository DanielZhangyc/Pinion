package wine

import (
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"syscall"

	"pinion/internal/paths"
)

const channelStateName = ".channel-state.json"

type channelState struct {
	Sequence       uint64 `json:"sequence"`
	PayloadSHA256  string `json:"payloadSha256"`
	Envelope       []byte `json:"envelope"`
	EnvelopeSHA256 string `json:"envelopeSha256"`
}

func lockChannel(root string) (*os.File, error) {
	if _, err := managedDirectory(root); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(filepath.Join(root, ".channel.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return file, nil
}

// A fresh installation without a saved sequence cannot detect replay of a valid signed channel.
func readChannelState(root string) (channelState, ChannelPayload, error) {
	return readSignedFile(filepath.Join(root, channelStateName))
}

func readSignedFile(path string) (channelState, ChannelPayload, error) {
	var state channelState
	before, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return state, ChannelPayload{}, nil
	}
	if err != nil {
		return state, ChannelPayload{}, err
	}
	if !before.Mode().IsRegular() {
		return state, ChannelPayload{}, os.ErrPermission
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return state, ChannelPayload{}, err
	}
	info, err := f.Stat()
	if err != nil {
		return state, ChannelPayload{}, errors.Join(err, f.Close())
	}
	stat := info.Sys().(*syscall.Stat_t)
	if !os.SameFile(before, info) || info.Mode() != 0600 || int(stat.Uid) != os.Geteuid() || stat.Nlink != 1 {
		return state, ChannelPayload{}, errors.Join(os.ErrPermission, f.Close())
	}
	const limit = 2 * channelLimit
	raw, readErr := io.ReadAll(io.LimitReader(f, limit+1))
	if err := errors.Join(readErr, f.Close()); err != nil {
		return state, ChannelPayload{}, err
	}
	if len(raw) > limit || json.Unmarshal(raw, &state, json.RejectUnknownMembers(true)) != nil {
		return state, ChannelPayload{}, errInvalidChannel
	}
	p, digest, err := verifyChannel(state.Envelope)
	if err != nil || p.Sequence != state.Sequence || digest != state.PayloadSHA256 || state.EnvelopeSHA256 != fmt.Sprintf("%x", sha256.Sum256(state.Envelope)) {
		return state, ChannelPayload{}, errInvalidChannel
	}
	return state, p, nil
}

func saveChannel(root string, state channelState) error {
	return saveSignedFile(filepath.Join(root, channelStateName), state)
}

func saveSignedFile(path string, state channelState) (resultErr error) {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".channel-state-*")
	if err != nil {
		return err
	}
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(resultErr, os.Remove(f.Name()))
		}
	}()
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func acceptChannel(ctx context.Context, root string, raw []byte) (payload ChannelPayload, resultErr error) {
	p, digest, err := verifyChannel(raw)
	if err != nil {
		return ChannelPayload{}, err
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return ChannelPayload{}, err
	}
	lock, err := lockChannel(root)
	if err != nil {
		return ChannelPayload{}, err
	}
	defer func() { resultErr = errors.Join(resultErr, lock.Close()) }()
	old, _, err := readChannelState(root)
	if err != nil {
		return ChannelPayload{}, err
	}
	if err := ctx.Err(); err != nil {
		return ChannelPayload{}, err
	}
	if p.Sequence < old.Sequence || p.Sequence == old.Sequence && digest != old.PayloadSHA256 {
		return ChannelPayload{}, ErrChannelRollback
	}
	if p.Sequence > old.Sequence {
		if err := saveChannel(root, channelState{Sequence: p.Sequence, PayloadSHA256: digest, Envelope: raw, EnvelopeSHA256: fmt.Sprintf("%x", sha256.Sum256(raw))}); err != nil {
			return ChannelPayload{}, err
		}
	}
	return p, nil
}

// CheckChannel accepts only the embedded stable channel. The caller supplies mygo.IsDev() and mygo.App.Version().
func CheckChannel(ctx context.Context, root string, dev bool, appVersion string, baseline PackageDescriptor) (*ChannelTarget, error) {
	if dev || appVersion == "" || len(TrustedChannelPublicKeys) == 0 || !channelURL(TrustedChannelURL, "/pinion/channel/stable.json") {
		return nil, ErrChannelDisabled
	}
	version, err := stableVersion(appVersion)
	if err != nil {
		return nil, err
	}
	if root == "" {
		layout, err := paths.Resolve()
		if err != nil {
			return nil, err
		}
		root = filepath.Join(layout.Data, "Runtime")
	}
	if !filepath.IsAbs(root) {
		return nil, os.ErrInvalid
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, TrustedChannelURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := packageClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK || len(resp.Header.Values("Content-Encoding")) != 0 || resp.ContentLength > channelLimit {
		return nil, errors.Join(errInvalidChannel, resp.Body.Close())
	}
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, channelLimit+1))
	if err := errors.Join(readErr, resp.Body.Close()); err != nil {
		return nil, err
	}
	p, err := acceptChannel(ctx, root, raw)
	if err != nil {
		return nil, err
	}
	return p.selectTarget(version, baseline), nil
}

// Caller holds the install lock and retains the returned lock through the commit.
func (t *ChannelTarget) lockAuthorized(ctx context.Context, root string, d PackageDescriptor, delta *ChannelDelta) (*os.File, channelState, error) {
	lock, err := lockChannel(root)
	if err != nil {
		return nil, channelState{}, err
	}
	state, p, err := readChannelState(root)
	if err == nil {
		err = t.authorize(p, d, delta, appVersion(ctx))
	}
	if err != nil {
		return nil, channelState{}, errors.Join(err, lock.Close())
	}
	return lock, state, nil
}

func (t *ChannelTarget) checkAuthorized(ctx context.Context, root string, d PackageDescriptor) error {
	lock, _, err := t.lockAuthorized(ctx, root, d, nil)
	if err != nil {
		return err
	}
	return lock.Close()
}
