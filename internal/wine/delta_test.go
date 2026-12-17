package wine

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json/v2"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestDeltaMetadataLimits(t *testing.T) {
	r := testRelease("r3")
	d, delta := r.Descriptor(), r.Deltas[0]
	idx := deltaIndex{Schema: 1, FromID: delta.FromID, FromManifestSHA256: delta.FromManifestSHA256, ToID: d.ID, ToManifestSHA256: d.ManifestSHA256, Reuse: []reuseEntry{{Path: "a", Size: 1, Mode: 0644}, {Path: "b", Size: 2, Mode: 0600}}}
	raw, err := json.Marshal(idx)
	if err != nil {
		t.Fatal(err)
	}
	read := func(body []byte) error {
		var buf bytes.Buffer
		w := tar.NewWriter(&buf)
		if err := w.WriteHeader(&tar.Header{Name: deltaName, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(body); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		_, _, err := readDeltaIndex(tar.NewReader(&buf), d, &delta)
		return err
	}
	if err := read(raw); err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{
		{`"b"`, `"a"`}, {`"a"`, `"z"`}, {`"b"`, `"runtime.json"`}, {`"b"`, `"../x"`},
		{`"size":1`, `"size":9223372036854775807`}, {`"mode":420`, `"mode":4095`}, {`,"mode":420`, ``},
		{`"fromId":"r1"`, `"fromId":"r2"`}, {`"schema":1`, `"schema":1,"schema":1`},
	} {
		if err := read(bytes.Replace(raw, []byte(pair[0]), []byte(pair[1]), 1)); err == nil {
			t.Errorf("accepted %v", pair)
		}
	}
	if err := read(bytes.Repeat([]byte(" "), deltaLimit+1)); err == nil {
		t.Fatal("oversized index")
	}
	d.UnpackedSize = math.MaxInt64
	if err := extractPackage(t.Context(), nil, "", d, "", nil, nil); !errors.Is(err, errArchiveContent) {
		t.Fatal(err)
	}
}

func TestDeltaPathConflicts(t *testing.T) {
	res1, _, d, full, archive, delta := deltaFixture(t)
	base, err := Provision(t.Context(), ProvisionOptions{InstallRoot: filepath.Join(t.TempDir(), "Runtime"), ResourcesDir: res1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(full, deltaName), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := BuildDelta(t.Context(), base.Root, full, d, filepath.Join(t.TempDir(), "ignored")); err != nil || got != nil {
		t.Fatal(got, err)
	}
	data, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"collision", "parent", "dangling", "directory", "loop", "outside", "hardlink", "special", "overlap", "case", "normalized", "crc", "extra", "no-index", "bad-order"} {
		t.Run(mode, func(t *testing.T) {
			z, err := gzip.NewReader(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			reader := tar.NewReader(z)
			var buf bytes.Buffer
			gz := gzip.NewWriter(&buf)
			w := tar.NewWriter(gz)
			for {
				h, err := reader.Next()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				if h.Name == deltaName && mode == "no-index" {
					continue
				}
				if mode == "bad-order" && h.Name == "runtime.json" {
					h.Name = "wrong"
				}
				if h.Name == "link" {
					switch mode {
					case "collision":
						h.Name = "added"
					case "parent":
						h.Name = "media"
					case "dangling":
						h.Linkname = "absent"
					case "directory":
						h.Linkname = "media"
					case "loop":
						h.Linkname = "link"
					case "outside":
						h.Linkname = "../outside"
					case "hardlink":
						h.Typeflag = tar.TypeLink
					case "special":
						h.Typeflag = tar.TypeFifo
						h.Linkname = ""
					case "overlap":
						h.Name = "media/shared"
					case "case":
						h.Name = "ADDED"
					case "normalized":
						h.Format = tar.FormatPAX
						h.Name = "é"
						if err := w.WriteHeader(h); err != nil {
							t.Fatal(err)
						}
						h.Name = "e\u0301"
					}
				}
				if err := w.WriteHeader(h); err != nil {
					t.Fatal(err)
				}
				if _, err := io.Copy(w, reader); err != nil {
					t.Fatal(err)
				}
			}
			if err := errors.Join(z.Close(), w.Close(), gz.Close()); err != nil {
				t.Fatal(err)
			}
			raw := buf.Bytes()
			if mode == "crc" {
				raw[len(raw)-8] ^= 1
			}
			if mode == "extra" {
				raw = append(raw, 1)
			}
			f, err := os.CreateTemp(t.TempDir(), "invalid")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.Write(raw); err != nil {
				t.Fatal(err)
			}
			err = extractPackage(t.Context(), f, t.TempDir(), d, base.Root, delta, func(string, int64, int64) {})
			if closeErr := f.Close(); closeErr != nil {
				t.Fatal(closeErr)
			}
			if err == nil {
				t.Fatalf("accepted %s", mode)
			}
			if !canRetryFull(err) {
				t.Errorf("archive corruption not classified: %v", err)
			}
		})
	}
}

func TestRejectTrailingGzip(t *testing.T) {
	resources, d := buildUpgradePackage(t, "r1")
	f, err := os.OpenFile(filepath.Join(resources, d.Archive), os.O_RDWR|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	z := gzip.NewWriter(f)
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	err = extractPackage(t.Context(), f, t.TempDir(), d, "", nil, func(string, int64, int64) {})
	if closeErr := f.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err == nil {
		t.Fatal("accepted extra gzip member")
	}
}
