package wine

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

const stableKey = "channel/stable.json"

type PublishOptions struct {
	Archive, MinVersion, MaxVersion, KeyID, KeyPath, Descriptor string
	DeltaFrom                                                   []string
	RemoveRelease, RemoveDelta                                  string
	Initialize, PublishChannel, VerifyOnly, AllowR2Dev, Offline bool
}

func newR2Client(debug bool) (*r2Client, error) {
	account := os.Getenv("R2_ACCOUNT_ID")
	c := &r2Client{access: os.Getenv("R2_ACCESS_KEY_ID"), secret: os.Getenv("R2_SECRET_ACCESS_KEY"), bucket: os.Getenv("R2_BUCKET"), prefix: strings.Trim(os.Getenv("R2_KEY_PREFIX"), "/"), public: strings.TrimRight(os.Getenv("R2_PUBLIC_BASE_URL"), "/")}
	if c.prefix == "" {
		c.prefix = "pinion"
	}
	if !regexp.MustCompile("^[a-zA-Z0-9]+$").MatchString(account) || !regexp.MustCompile("^[a-z0-9][a-z0-9-]*$").MatchString(c.bucket) || c.access == "" || c.secret == "" {
		return nil, errors.New("missing or invalid R2 credentials or bucket")
	}
	u, err := url.Parse(c.public)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" || u.Port() != "" && u.Port() != "443" || c.public != "https://"+u.Host {
		return nil, errors.New("invalid R2 public base URL")
	}
	if debug {
		if !strings.HasSuffix(u.Hostname(), ".r2.dev") {
			return nil, errors.New("debug requires r2.dev")
		}
	} else if !channelURL(c.public+"/"+c.prefix+"/"+stableKey, "/pinion/channel/stable.json") || c.public+"/"+c.prefix+"/"+stableKey != TrustedChannelURL || strings.HasSuffix(u.Hostname(), ".r2.dev") {
		return nil, ErrChannelDisabled
	}
	c.endpoint = "https://" + account + ".r2.cloudflarestorage.com"
	c.client = http.Client{Timeout: 30 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return c, nil
}

func (c *r2Client) readStable(ctx context.Context, public, init bool) (ChannelPayload, string, []byte, error) {
	var p ChannelPayload
	resp, err := c.request(ctx, "GET", stableKey, nil, nil, nil, public)
	if err != nil {
		return p, "", nil, err
	}
	body, err := readR2(resp, channelLimit)
	if err != nil {
		return p, "", nil, err
	}
	if init && resp.StatusCode == 404 {
		return ChannelPayload{Schema: 1, Channel: "stable", Releases: []ChannelRelease{}}, "", nil, nil
	}
	if init || resp.StatusCode != 200 {
		return p, "", nil, fmt.Errorf("unexpected stable GET HTTP %d", resp.StatusCode)
	}
	var tag string
	if !public {
		tag, err = strongETag(resp.Header)
		if err != nil {
			return p, "", nil, err
		}
	}
	p, _, err = verifyChannel(body)
	return p, tag, body, err
}

func (c *r2Client) confirm(ctx context.Context, raw []byte) error {
	for _, public := range []bool{false, true} {
		_, _, got, err := c.readStable(ctx, public, false)
		if err != nil {
			return err
		}
		if !bytes.Equal(raw, got) {
			return errors.New("stable channel differs after write or CAS conflict")
		}
	}
	return nil
}

func (c *r2Client) commit(ctx context.Context, raw []byte, tag string) error {
	h := http.Header{"Content-Type": {"application/json"}, "Cache-Control": {stableCache}}
	if tag == "" {
		h.Set("If-None-Match", "*")
	} else {
		h.Set("If-Match", tag)
	}
	resp, err := c.request(ctx, "PUT", stableKey, nil, h, raw, false)
	if err == nil {
		body, readErr := readR2(resp, 1<<20)
		if resp.StatusCode == 200 && readErr == nil && r2ErrorResponse(body) {
			return errors.New("stable PUT rejected in HTTP 200 response")
		}
		if resp.StatusCode != 200 && resp.StatusCode != 412 && resp.StatusCode != 409 && resp.StatusCode != 408 && resp.StatusCode < 500 {
			return fmt.Errorf("stable PUT HTTP %d", resp.StatusCode)
		}
	}
	return c.confirm(ctx, raw)
}

func (o PublishOptions) update(p *ChannelPayload, r ChannelRelease) error {
	id := r.ID
	if o.RemoveRelease != "" {
		id = o.RemoveRelease
	}
	to, from, ok := strings.Cut(o.RemoveDelta, ":")
	if o.RemoveDelta != "" {
		if !ok || !validRuntimeID(from) {
			return errors.New("expected -remove-delta TO:FROM")
		}
		id = to
	}
	index := slices.IndexFunc(p.Releases, func(old ChannelRelease) bool { return old.ID == id })
	if index < 0 {
		if r.ID == "" || o.VerifyOnly {
			return ErrReleaseWithdrawn
		}
		p.Releases = append(p.Releases, r)
		return nil
	}
	old := &p.Releases[index]
	if o.RemoveRelease != "" {
		p.Releases = slices.Delete(p.Releases, index, index+1)
		return nil
	}
	if o.RemoveDelta != "" {
		i := slices.IndexFunc(old.Deltas, func(d ChannelDelta) bool { return d.FromID == from })
		if i < 0 {
			return ErrDeltaWithdrawn
		}
		old.Deltas = slices.Delete(old.Deltas, i, i+1)
		return nil
	}
	if old.Descriptor() != r.Descriptor() {
		return errors.New("immutable release conflict")
	}
	if o.VerifyOnly {
		// An explicit minimum with no maximum requests an unbounded release.
		if o.MinVersion != "" && !sameBound(o.MinVersion, old.MinAppVersion) ||
			(o.MinVersion != "" || o.MaxVersion != "") && !sameBound(o.MaxVersion, *old.MaxAppVersion) {
			return ErrRuntimeIncompatible
		}
	}
	for _, delta := range r.Deltas {
		i := slices.IndexFunc(old.Deltas, func(d ChannelDelta) bool { return d.FromID == delta.FromID })
		if i < 0 {
			if o.VerifyOnly {
				return ErrDeltaWithdrawn
			}
			old.Deltas = append(old.Deltas, delta)
		} else if old.Deltas[i] != delta {
			return errors.New("withdraw previous delta before replacing it")
		}
	}
	if !o.VerifyOnly {
		old.MinAppVersion, old.MaxAppVersion = r.MinAppVersion, r.MaxAppVersion
	}
	return nil
}

func sameBound(requested, signed string) bool {
	if requested == "" || signed == "" {
		return requested == signed
	}
	want, err := stableVersion(requested)
	got, signedErr := stableVersion(signed)
	return err == nil && signedErr == nil && want == got
}

func (o PublishOptions) sign(p ChannelPayload) ([]byte, error) {
	info, err := os.Lstat(o.KeyPath)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() != ed25519.SeedSize {
		return nil, errors.New("expected private 0600 Ed25519 seed")
	}
	seed, err := os.ReadFile(o.KeyPath)
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("cannot load signing key")
	}
	raw, err := signChannel(p, o.KeyID, ed25519.NewKeyFromSeed(seed))
	if err != nil {
		return nil, err
	}
	_, _, err = verifyChannel(raw)
	return raw, err
}

func PublishRuntime(ctx context.Context, o PublishOptions) error {
	remove := o.RemoveRelease != "" || o.RemoveDelta != ""
	switch {
	case remove && (o.RemoveRelease != "" && o.RemoveDelta != "" || o.Archive != "" || len(o.DeltaFrom) > 0 || o.Initialize || o.Descriptor != "" || !o.PublishChannel):
		return errors.New("withdraw exactly one release or delta with -publish-channel")
	case !remove && o.Archive == "" || len(o.DeltaFrom) > 3:
		return errors.New("provide a full archive and at most three delta sources")
	case o.Initialize && !o.PublishChannel || o.PublishChannel && (o.VerifyOnly || o.AllowR2Dev || o.Offline):
		return errors.New("invalid channel publication mode")
	case o.Descriptor != "" && (!o.PublishChannel && !o.VerifyOnly || o.AllowR2Dev || o.Offline):
		return errors.New("descriptor output requires signed channel publication or verification")
	case o.Offline && (o.VerifyOnly || o.AllowR2Dev):
		return errors.New("offline validation cannot verify remote objects")
	}
	if o.Offline {
		if !channelURL(TrustedChannelURL, "/pinion/channel/stable.json") {
			return ErrChannelDisabled
		}
		return (&r2Client{public: strings.TrimSuffix(TrustedChannelURL, "/pinion/channel/stable.json"), prefix: "pinion"}).publish(ctx, o)
	}
	c, err := newR2Client(o.AllowR2Dev)
	if err != nil {
		return err
	}
	return c.publish(ctx, o)
}

func (c *r2Client) publish(ctx context.Context, o PublishOptions) (resultErr error) {
	stage, err := os.MkdirTemp("", "pinion-publish-*")
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, os.RemoveAll(stage)) }()
	var release ChannelRelease
	var objects []r2Archive
	if o.Archive != "" {
		release, objects, err = o.prepare(ctx, stage, c.public+"/"+c.prefix)
		if err != nil {
			return err
		}
	}
	var raw []byte
	var tag string
	var p ChannelPayload
	if o.PublishChannel || o.VerifyOnly && !o.AllowR2Dev {
		p, tag, raw, err = c.readStable(ctx, false, o.Initialize)
		if err != nil {
			return err
		}
		if err := o.update(&p, release); err != nil {
			return err
		}
		if o.PublishChannel {
			p.Sequence++
			p.PublishedAt = time.Now().UTC().Format(time.RFC3339)
			raw, err = o.sign(p)
			if err != nil {
				return err
			}
		}
	}
	if o.Offline {
		return (ChannelPayload{Schema: 1, Channel: "stable", Sequence: 1, PublishedAt: time.Now().UTC().Format(time.RFC3339), Releases: []ChannelRelease{release}}).validate()
	}
	for _, a := range objects {
		if o.VerifyOnly {
			err = c.checkArchive(ctx, a, false)
		} else {
			err = c.upload(ctx, a)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", a.key, err)
		}
		if err := c.checkArchive(ctx, a, true); err != nil {
			return fmt.Errorf("%s: %w", a.key, err)
		}
		fmt.Fprintf(os.Stderr, "verified GET 200 and Range 206: %s (%d bytes, sha256 %s)\n", a.key, a.size, a.hash)
	}
	if o.PublishChannel {
		if err := c.commit(ctx, raw, tag); err != nil {
			return err
		}
	} else if raw != nil {
		if err := c.confirm(ctx, raw); err != nil {
			return err
		}
	}
	if raw != nil {
		fmt.Fprintf(os.Stderr, "verified private and public stable sequence %d\n", p.Sequence)
	}
	if o.Descriptor != "" {
		return writeDescriptor(o.Descriptor, release.Descriptor())
	}
	return nil
}
