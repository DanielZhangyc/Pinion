package wine

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestR2DeltaRepeat(t *testing.T) {
	testChannel(t)
	from, _, d, full, first, delta := deltaFixture(t)
	source := filepath.Join(t.TempDir(), "source")
	old, err := ReadPackageDescriptor(filepath.Join(from, PackageDescriptorName))
	if err != nil {
		t.Fatal(err)
	}
	if err := expandArchive(t.Context(), filepath.Join(from, old.Archive), source, old, "", nil); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"runtime.json", "added", "media"} {
		stamp := time.Unix(1234567890, 0)
		if err := os.Chtimes(filepath.Join(full, name), stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	next := filepath.Join(t.TempDir(), "second")
	again, err := BuildDelta(t.Context(), source, full, d, next)
	if err != nil || again == nil || *again != *delta {
		t.Fatal("delta identity changed", delta, again, err)
	}
	one, err := os.ReadFile(first)
	if err != nil {
		t.Fatal(err)
	}
	two, err := os.ReadFile(next)
	if err != nil || !bytes.Equal(one, two) {
		t.Fatal("delta bytes changed", err)
	}
}

func TestR2Publish(t *testing.T) {
	key := testChannel(t)
	from, to, d, _, _, _ := deltaFixture(t)
	dir := t.TempDir()
	o := PublishOptions{Archive: filepath.Join(to, PackageArchiveName), DeltaFrom: []string{filepath.Join(from, PackageArchiveName)}, KeyPath: filepath.Join(dir, "seed"), KeyID: "test", MinVersion: "0.4.0", Offline: true}
	if err := os.WriteFile(o.KeyPath, key.Seed(), 0600); err != nil {
		t.Fatal(err)
	}
	// A second distinct source is supplied as a plain archive without a sidecar.
	src := filepath.Join(dir, "src")
	if err := expandArchive(t.Context(), o.Archive, src, d, "", nil); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(src, "runtime.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	m["id"] = "r0"
	body, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, body, 0600); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	if _, err := PackageRuntime(t.Context(), src, out, ""); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(out, PackageDescriptorName)); err != nil {
		t.Fatal(err)
	}
	o.DeltaFrom = append(o.DeltaFrom, filepath.Join(out, PackageArchiveName))
	if err := PublishRuntime(t.Context(), o); err != nil {
		t.Fatal(err)
	}
	o.Offline = false
	o.Initialize = true
	o.PublishChannel = true
	o.Descriptor = filepath.Join(dir, "out", PackageDescriptorName)
	var mu sync.Mutex
	objects := map[string][]byte{}
	metadata := map[string]http.Header{}
	ranges := map[string]bool{}
	mode := "range"
	writes := 0
	channel := "/pinion/" + stableKey
	tag := func() string { return fmt.Sprintf("\"revision-%d\"", writes) }
	c := testR2(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		path, private := strings.CutPrefix(r.URL.Path, "/bucket")
		auth := r.Header.Get("Authorization")
		if private != (auth != "") || !strings.HasPrefix(path, "/pinion/") || r.Header.Get("Accept-Encoding") != "identity" {
			t.Error("wrong public/private request")
		}
		if r.Method == "PUT" {
			if !private {
				t.Error("public write")
			}
			data, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				return
			}
			if path == channel {
				if mode == "error" {
					fmt.Fprint(w, "<Error><Message>secretCanary</Message></Error>")
					return
				}
				if len(ranges) != 3 || r.Header.Get("Cache-Control") != stableCache || r.Header.Get("Content-Type") != "application/json" {
					t.Error("premature or invalid channel PUT")
				}
				if writes == 0 {
					if r.Header.Get("If-None-Match") != "*" || !strings.Contains(auth, "if-none-match") {
						t.Error("missing init condition")
					}
				} else if r.Header.Get("If-Match") != tag() || !strings.Contains(auth, "if-match") {
					t.Error("missing CAS")
				}
				if mode == "conflict" {
					w.WriteHeader(412)
					return
				}
				writes++
			} else {
				if _, ok := objects[path]; ok {
					w.WriteHeader(412)
					return
				}
				if r.Header.Get("X-Amz-Meta-Runtime-Id") != d.ID || r.Header.Get("X-Amz-Meta-Sha256") != fmt.Sprintf("%x", sha256.Sum256(data)) || r.Header.Get("Cache-Control") != immutableCache || r.Header.Get("Content-Type") != "application/gzip" || r.Header.Get("If-None-Match") != "*" {
					t.Error("missing immutable headers")
				}
				if strings.Contains(path, "delta-from") && (r.Header.Get("X-Amz-Meta-From-Id") == "" || !validDigest(r.Header.Get("X-Amz-Meta-From-Manifest-Sha256"))) {
					t.Error("missing delta metadata")
				}
			}
			objects[path] = data
			metadata[path] = r.Header.Clone()
			if mode == "unknown" && path == channel {
				w.WriteHeader(503)
			}
			if mode == "ambiguous" && path == channel {
				fmt.Fprint(w, "<Result")
			}
			return
		}
		data, ok := objects[path]
		if !ok {
			w.WriteHeader(404)
			return
		}
		if path == channel {
			if mode == "weak" {
				w.Header().Set("ETag", "W/"+tag())
			} else {
				w.Header().Set("ETag", tag())
			}
			if mode == "stale" && !private {
				data = []byte("stale")
			}
		}
		if r.Method == "HEAD" {
			for k, v := range metadata[path] {
				if strings.HasPrefix(k, "X-Amz-Meta-") || k == "Content-Type" || k == "Cache-Control" {
					w.Header()[k] = v
				}
			}
			w.Header().Set("Content-Length", fmt.Sprint(len(data)))
			return
		}
		if !private && r.Header.Get("Range") != "" {
			ranges[path] = true
			if mode == "range" {
				data = bytes.Clone(data)
				data[len(data)/2]++
			}
		}
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
	})
	setMode := func(s string) { mu.Lock(); defer mu.Unlock(); mode = s }
	check := func(sequence int, n, nd int) {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		p, _, err := verifyChannel(objects[channel])
		if err != nil || writes != sequence || int(p.Sequence) != sequence || len(p.Releases) != n || n > 0 && len(p.Releases[0].Deltas) != nd {
			t.Fatal(writes, p, err)
		}
	}
	if c.publish(t.Context(), o) == nil {
		t.Fatal("bad public Range accepted")
	}
	if _, err := os.Stat(o.Descriptor); !os.IsNotExist(err) {
		t.Fatal("early descriptor")
	}
	setMode("unknown")
	if err := c.publish(t.Context(), o); err != nil {
		t.Fatal(err)
	}
	check(1, 1, 2)
	if got, err := VerifyRuntimeDescriptor(o.Descriptor); err != nil || got != d {
		t.Fatal(got, err)
	}
	if c.publish(t.Context(), o) == nil {
		t.Fatal("initialized twice")
	}
	o.Initialize = false
	o.PublishChannel = false
	o.VerifyOnly = true
	o.MinVersion = "v0.4.0"
	setMode("")
	if err := c.publish(t.Context(), o); err != nil {
		t.Fatal(err)
	}
	check(1, 1, 2)
	for _, bounds := range [][2]string{{"0.3.0", ""}, {"0.4.0", "0.6.0"}} {
		verify := o
		verify.DeltaFrom = nil
		verify.MinVersion, verify.MaxVersion = bounds[0], bounds[1]
		verify.Descriptor = filepath.Join(dir, "incompatible")
		if c.publish(t.Context(), verify) == nil {
			t.Error("accepted different signed bounds", bounds)
		}
		if _, err := os.Stat(verify.Descriptor); !os.IsNotExist(err) {
			t.Error("wrote incompatible descriptor")
		}
	}
	setMode("stale")
	o.Descriptor = filepath.Join(dir, "must-not-write")
	if c.publish(t.Context(), o) == nil {
		t.Fatal("accepted stale public")
	}
	if _, err := os.Stat(o.Descriptor); !os.IsNotExist(err) {
		t.Fatal("stale descriptor")
	}
	remove := PublishOptions{PublishChannel: true, KeyPath: o.KeyPath, KeyID: o.KeyID, RemoveDelta: "r2:r1"}
	for _, failure := range []string{"weak", "conflict", "error"} {
		setMode(failure)
		err := c.publish(t.Context(), remove)
		if err == nil || failure == "error" && err.Error() != "stable PUT rejected in HTTP 200 response" {
			t.Fatal(failure)
		}
		check(1, 1, 2)
	}
	setMode("ambiguous")
	if err := c.publish(t.Context(), remove); err != nil {
		t.Fatal(err)
	}
	check(2, 1, 1)
	remove.RemoveDelta = ""
	remove.RemoveRelease = "r2"
	if err := c.publish(t.Context(), remove); err != nil {
		t.Fatal(err)
	}
	check(3, 0, 0)
}

func TestR2Gates(t *testing.T) {
	testChannel(t)
	file := filepath.Join(t.TempDir(), "descriptor")
	d := testRelease("r2").Descriptor()
	if err := writeDescriptor(file, d); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{strings.Replace(string(data), "example.com", "x.r2.dev", 1), strings.Replace(string(data), "example.com", "example.com:444", 1), strings.Replace(string(data), ".tar.gz\"", ".tar.gz?x\"", 2), strings.Replace(string(data), "{", "{\"schema\":1,", 1), string(data) + "{}", strings.Replace(string(data), "\"id\"", "\"ID\"", 1)} {
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := VerifyRuntimeDescriptor(file); err == nil {
			t.Fatal("descriptor accepted")
		}
	}
	for _, o := range []PublishOptions{{Archive: "a", DeltaFrom: []string{"1", "2", "3", "4"}}, {Archive: "a", PublishChannel: true, AllowR2Dev: true}, {Archive: "a", Initialize: true}, {RemoveRelease: "r1", RemoveDelta: "r1:r0", PublishChannel: true}} {
		if err := PublishRuntime(t.Context(), o); err == nil {
			t.Fatal(o)
		}
	}
	for _, tag := range []string{"", "abc", "W/\"x\"", "\"a\", \"b\""} {
		h := http.Header{}
		h.Set("ETag", tag)
		if _, err := strongETag(h); err == nil {
			t.Fatal(tag)
		}
	}
}
