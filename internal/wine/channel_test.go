package wine

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
)

func testChannel(t *testing.T) ed25519.PrivateKey {
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	host, url, keys := TrustedRuntimeHost, TrustedChannelURL, TrustedChannelPublicKeys
	t.Cleanup(func() { TrustedRuntimeHost, TrustedChannelURL, TrustedChannelPublicKeys = host, url, keys })
	TrustedRuntimeHost = "example.com"
	TrustedChannelURL = "https://example.com/pinion/channel/stable.json"
	TrustedChannelPublicKeys = map[string]ed25519.PublicKey{"test": pub}
	return key
}

func testRelease(id string) ChannelRelease {
	digest := strings.Repeat("a", 64)
	path := "https://example.com/pinion/runtimes/" + id + "/"
	return ChannelRelease{ID: id, MinAppVersion: "0.4.0", MaxAppVersion: new(""), Archive: PackageArchiveName, Size: 100, SHA256: digest, UnpackedSize: 200, ManifestSHA256: digest, URL: path + PackageArchiveName, Deltas: []ChannelDelta{{FromID: "r1", FromManifestSHA256: digest, Size: 10, SHA256: digest, URL: path + "delta-from-r1-" + digest + ".tar.gz"}}}
}

func signedBody(t *testing.T, key ed25519.PrivateKey, domain string, body []byte) []byte {
	sig := ed25519.Sign(key, append([]byte(domain), body...))
	raw, err := json.Marshal(channelEnvelope{Schema: 1, KeyID: "test", Signature: base64.StdEncoding.EncodeToString(sig), Payload: base64.StdEncoding.EncodeToString(body)})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func testEnvelope(t *testing.T, key ed25519.PrivateKey, sequence uint64, releases ...ChannelRelease) []byte {
	body, err := json.Marshal(ChannelPayload{Schema: 1, Channel: "stable", Sequence: sequence, PublishedAt: "2026-12-17T12:00:00Z", Releases: releases})
	if err != nil {
		t.Fatal(err)
	}
	return signedBody(t, key, "pinion-runtime-channel-v1\n", body)
}

func TestStrictChannel(t *testing.T) {
	key := testChannel(t)
	raw := testEnvelope(t, key, 1, testRelease("r3"))
	p, _, err := verifyChannel(raw)
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if signed, err := signChannel(p, "test", key); err != nil || !bytes.Equal(signed, raw) {
		t.Fatal("sender mismatch", err)
	}
	if _, err := signChannel(p, strings.Repeat("s", channelLimit), key); err == nil {
		t.Fatal("oversized envelope signed")
	}
	reject := func(b []byte) {
		t.Helper()
		if _, _, err := verifyChannel(b); err == nil {
			t.Errorf("invalid channel accepted (%d bytes)", len(b))
		}
	}
	for _, b := range [][]byte{raw, body} {
		for _, bad := range [][]byte{
			bytes.Replace(b, []byte(`"schema"`), []byte(`"Schema"`), 1),
			bytes.Replace(b, []byte(`"schema"`), []byte(`"schema":1,"schema"`), 1),
			bytes.Replace(b, []byte(`"schema"`), []byte(`"extra":1,"schema"`), 1),
			append(bytes.Clone(b), []byte("{}")...),
			bytes.Replace(b, []byte(`"schema"`), []byte{'"', 0xff, '"'}, 1),
		} {
			if bytes.Equal(b, body) {
				bad = signedBody(t, key, channelDomain, bad)
			}
			reject(bad)
		}
	}
	reject(signedBody(t, key, "", body))
	reject(signedBody(t, key, channelDomain, bytes.Replace(body, []byte(`"deltas":[`), []byte(`"deltas":null,"extra":[`), 1)))
	noDeltas := testRelease("r3")
	noDeltas.Deltas = nil
	plain, err := json.Marshal(ChannelPayload{Schema: 1, Channel: "stable", Sequence: 2, PublishedAt: p.PublishedAt, Releases: []ChannelRelease{noDeltas}})
	if err != nil {
		t.Fatal(err)
	}
	reject(signedBody(t, key, channelDomain, bytes.Replace(plain, []byte(`"id":`), []byte(`"deltas":null,"id":`), 1)))
	reject(bytes.Replace(raw, []byte("test"), []byte("unknown"), 1))
	reject(bytes.Replace(raw, []byte(`"signature":"`), []byte(`"signature":"AAAA`), 1))
	TrustedChannelPublicKeys["nil"] = nil
	reject(bytes.Replace(raw, []byte("test"), []byte("nil"), 1))
	padded := append(bytes.Clone(raw), bytes.Repeat([]byte(" "), channelLimit-len(raw))...)
	if _, _, err := verifyChannel(padded); err != nil {
		t.Fatal(err)
	}
	reject(append(padded, ' '))
	reject(testEnvelope(t, key, 0))
	reject(testEnvelope(t, key, 1, testRelease("r3"), testRelease("r3")))
	for _, change := range []func(*ChannelRelease){
		func(r *ChannelRelease) { r.ID = "../r3" },
		func(r *ChannelRelease) { r.MaxAppVersion = nil },
		func(r *ChannelRelease) { r.MinAppVersion = "v0.4.0-beta" },
		func(r *ChannelRelease) { r.MaxAppVersion = new("0.3.0") },
		func(r *ChannelRelease) { r.ManifestSHA256 = strings.ToUpper(r.ManifestSHA256) },
		func(r *ChannelRelease) { r.Deltas = append(r.Deltas, r.Deltas[0]) },
		func(r *ChannelRelease) { r.Deltas[0].Size = r.Size },
		func(r *ChannelRelease) { r.Deltas[0].FromID = r.ID },
		func(r *ChannelRelease) { r.Deltas[0].URL += "?query" },
		func(r *ChannelRelease) { r.Deltas[0].FromManifestSHA256 = "invalid" },
	} {
		r := testRelease("r3")
		change(&r)
		reject(testEnvelope(t, key, 1, r))
	}
	for _, prefix := range []string{"http://example.com", "https://example.com:444", "https://other.example.com", "https://user\x40example.com", "https://example.com#", "https://example.com?"} {
		r := testRelease("r3")
		r.URL = strings.Replace(r.URL, "https://example.com", prefix, 1)
		reject(testEnvelope(t, key, 1, r))
	}
}

func TestChannelStateAndWithdrawal(t *testing.T) {
	key := testChannel(t)
	root := filepath.Join(t.TempDir(), "Runtime")
	r := testRelease("r3")
	higher := testRelease("r10")
	higher.MinAppVersion = "0.5.0"
	initial := testEnvelope(t, key, 2, r, higher)
	accept := func(raw []byte) (ChannelPayload, error) { return acceptChannel(t.Context(), root, raw) }
	p, err := accept(initial)
	if err != nil {
		t.Fatal(err)
	}
	state, _, err := readChannelState(root)
	if err != nil || !bytes.Equal(state.Envelope, initial) {
		t.Fatalf("state %v", err)
	}
	target := p.selectTarget("v0.4.0", r.Descriptor())
	if target == nil || target.ID() != "r3" || p.selectTarget("v0.5.0", r.Descriptor()).ID() != "r10" {
		t.Fatal("compatibility")
	}
	mismatch := r.Descriptor()
	mismatch.Size++
	if p.selectTarget("v0.4.0", mismatch) != nil {
		t.Fatal("baseline mismatch accepted")
	}
	if _, err := accept(initial); err != nil {
		t.Fatal(err)
	}
	for _, raw := range [][]byte{testEnvelope(t, key, 1, r), testEnvelope(t, key, 2, r)} {
		if _, err := accept(raw); !errors.Is(err, ErrChannelRollback) {
			t.Fatal(err)
		}
	}
	bad := testRelease("r11")
	bad.Size = 0
	if _, err := accept(testEnvelope(t, key, 5, r, bad)); err == nil {
		t.Fatal("invalid second release")
	}
	delta := r.Deltas[0]
	r.Deltas = nil
	if _, err := accept(testEnvelope(t, key, 3, r)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := target.lockAuthorized(t.Context(), root, r.Descriptor(), &delta); !errors.Is(err, ErrDeltaWithdrawn) {
		t.Fatal(err)
	}
	lock, _, err := target.lockAuthorized(t.Context(), root, r.Descriptor(), nil)
	if err != nil {
		t.Fatal(err)
	}
	withdrawn := testEnvelope(t, key, 4)
	if _, err := accept(withdrawn); !errors.Is(err, syscall.EWOULDBLOCK) {
		t.Errorf("commit lock %v", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := accept(withdrawn); err != nil {
		t.Fatal(err)
	}
	if _, _, err := target.lockAuthorized(t.Context(), root, r.Descriptor(), nil); !errors.Is(err, ErrReleaseWithdrawn) {
		t.Fatal(err)
	}
	if _, err := Provision(t.Context(), ProvisionOptions{InstallRoot: root, RemoteTarget: target}, nil); !errors.Is(err, ErrReleaseWithdrawn) {
		t.Fatal(err)
	}
	path := filepath.Join(root, channelStateName)
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := accept(withdrawn); !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "other")
	if err := os.Link(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := accept(withdrawn); !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := accept(initial); err == nil {
		t.Fatal("reset corrupted state")
	}
	if err := os.Rename(path, link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(link, path); err != nil {
		t.Fatal(err)
	}
	if _, err := accept(initial); !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
}

func TestWithdrawBeforeRange(t *testing.T) {
	key := testChannel(t)
	root := filepath.Join(t.TempDir(), "Runtime")
	r := testRelease("r3")
	p, err := acceptChannel(t.Context(), root, testEnvelope(t, key, 1, r))
	if err != nil {
		t.Fatal(err)
	}
	withdraw := testEnvelope(t, key, 2)
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if requests.Add(1) > 1 {
			http.NotFound(w, req)
			return
		}
		w.Header().Set("Content-Length", "100")
		if _, err := io.WriteString(w, "partial"); err != nil {
			t.Error(err)
		}
		w.(http.Flusher).Flush()
		if _, err := acceptChannel(t.Context(), root, withdraw); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	useTestServer(t, server)
	_, err = Provision(t.Context(), ProvisionOptions{InstallRoot: root, RemoteTarget: p.selectTarget("v0.4.0", PackageDescriptor{})}, nil)
	if !errors.Is(err, ErrReleaseWithdrawn) || requests.Load() != 1 {
		t.Fatalf("requests=%d err=%v", requests.Load(), err)
	}
	if got := prefixFile(t, filepath.Join(root, ".downloads"), r.SHA256+".tar.gz.part"); got != "partial" {
		t.Fatalf("partial %q", got)
	}
}

func useTestServer(t *testing.T, server *httptest.Server) {
	transport := packageClient.Transport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.TLSClientConfig = server.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	old := packageClient
	packageClient = &http.Client{Transport: transport, CheckRedirect: old.CheckRedirect}
	t.Cleanup(func() { packageClient = old; transport.CloseIdleConnections() })
}

func TestBaselineVersionTightened(t *testing.T) {
	key := testChannel(t)
	root := filepath.Join(t.TempDir(), "Runtime")
	r := testRelease("r3")
	if _, err := acceptChannel(t.Context(), root, testEnvelope(t, key, 1, r)); err != nil {
		t.Fatal(err)
	}
	r.MinAppVersion = "0.5.0"
	p, err := acceptChannel(t.Context(), root, testEnvelope(t, key, 2, r))
	if err != nil {
		t.Fatal(err)
	}
	if target := p.selectTarget("v0.4.0", r.Descriptor()); target != nil {
		t.Fatal(target)
	}
	if err := (*ChannelTarget)(nil).checkAuthorized(WithAppVersion(t.Context(), "0.4.0"), root, r.Descriptor()); !errors.Is(err, ErrRuntimeIncompatible) {
		t.Fatal("0.4.0 baseline bypassed 0.5.0 minimum", err)
	}
	if err := (*ChannelTarget)(nil).checkAuthorized(WithAppVersion(t.Context(), "0.5.0"), root, r.Descriptor()); err != nil {
		t.Fatal(err)
	}
}

func TestChannelHTTP(t *testing.T) {
	key := testChannel(t)
	raw := testEnvelope(t, key, 1, testRelease("r3"))
	for _, mode := range []string{"ok", "redirect", "encoding", "oversized"} {
		t.Run(mode, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/pinion/channel/stable.json" || r.Header.Get("Accept-Encoding") != "identity" {
					t.Error("request")
				}
				switch mode {
				case "redirect":
					http.Redirect(w, r, "/elsewhere", 302)
					return
				case "encoding":
					w.Header().Set("Content-Encoding", "gzip")
				case "oversized":
					w.(http.Flusher).Flush()
					if _, err := io.WriteString(w, strings.Repeat(" ", channelLimit)); err != nil {
						t.Error(err)
					}
				}
				if _, err := w.Write(raw); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			useTestServer(t, server)
			root := filepath.Join(t.TempDir(), "Runtime")
			for _, version := range []string{"", "0.4.0"} {
				if _, err := CheckChannel(t.Context(), root, version != "", version, PackageDescriptor{}); !errors.Is(err, ErrChannelDisabled) {
					t.Fatal(err)
				}
			}
			target, err := CheckChannel(t.Context(), root, false, "v0.4.0", PackageDescriptor{})
			if mode == "ok" {
				if err != nil || target.ID() != "r3" {
					t.Fatal(err)
				}
			} else if err == nil {
				t.Fatal("accepted invalid response")
			}
		})
	}
}

func TestChannelProductionTrust(t *testing.T) {
	if TrustedRuntimeHost != "dl.xy0v0.top" || TrustedChannelURL != "https://dl.xy0v0.top/pinion/channel/stable.json" {
		t.Fatal("unexpected production channel endpoint")
	}
	if len(TrustedChannelPublicKeys["k1"]) != ed25519.PublicKeySize {
		t.Fatal("missing production trust root")
	}
}

func TestChannelDisabledAndStateIntegrity(t *testing.T) {
	key := testChannel(t)
	root := filepath.Join(t.TempDir(), "Runtime")
	keys := TrustedChannelPublicKeys
	TrustedChannelPublicKeys = nil
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := CheckChannel(ctx, root, false, "0.4.0", PackageDescriptor{}); !errors.Is(err, ErrChannelDisabled) {
		t.Fatal(err)
	}
	TrustedChannelPublicKeys = keys
	TrustedChannelURL = ""
	if _, err := CheckChannel(t.Context(), root, false, "0.4.0", PackageDescriptor{}); !errors.Is(err, ErrChannelDisabled) {
		t.Fatal(err)
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	r := testRelease("r3")
	r.URL = strings.Replace(r.URL, "example.com", "example.com:443", 1)
	raw := testEnvelope(t, key, 1, r)
	if _, err := acceptChannel(t.Context(), root, raw); err != nil {
		t.Fatal(err)
	}
	state, _, err := readChannelState(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*channelState){
		func(s *channelState) { s.Sequence++ },
		func(s *channelState) { s.EnvelopeSHA256 = strings.Repeat("f", 64) },
		func(s *channelState) { s.PayloadSHA256 = strings.Repeat("f", 64) },
		func(s *channelState) { s.Envelope = testEnvelope(t, key, 2, r) },
	} {
		broken := state
		change(&broken)
		if err := saveChannel(root, broken); err != nil {
			t.Fatal(err)
		}
		if _, err := acceptChannel(t.Context(), root, raw); !errors.Is(err, errInvalidChannel) {
			t.Fatalf("corrupt state %v", err)
		}
	}
}
