package wine

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestDownloadRange(t *testing.T) {
	for _, tc := range []struct {
		name             string
		status           int
		span, body, want string
		retry, bad       bool
	}{
		{"resume", 206, "bytes 2-4/5", "cde", "abcde", false, false},
		{"wrong-range", 206, "bytes 1-3/5", "cde", "ab", false, true},
		{"wrong-length", 206, "bytes 2-4/5", "cd", "ab", false, true},
		{"reset", 200, "", "fresh", "fresh", false, false},
		{"unsatisfiable", 416, "", "", "", true, true},
		{"redirect", 302, "", "", "ab", false, true},
		{"short", 200, "", "123", "123", true, true},
		{"long", 200, "", "123456", "12345", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Range") != "bytes=2-" || r.Header.Get("Accept-Encoding") != "identity" {
					t.Error(r.Header)
				}
				if tc.span != "" {
					w.Header().Set("Content-Range", tc.span)
				}
				if tc.status == 302 {
					w.Header().Set("Location", "/again")
				}
				w.WriteHeader(tc.status)
				if tc.name == "short" || tc.name == "long" {
					w.(http.Flusher).Flush()
				}
				if _, err := io.WriteString(w, tc.body); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			root := t.TempDir()
			file, err := os.CreateTemp(root, "part")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := file.WriteString("ab"); err != nil {
				t.Fatal(err)
			}
			d := PackageDescriptor{URL: server.URL, Size: 5}
			retry, err := downloadAttempt(t.Context(), d, root, file, 2, func(string, int64, int64) {}, time.Minute)
			if (err != nil) != tc.bad || retry != tc.retry || tc.name == "short" && !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Errorf("retry=%t err=%v", retry, err)
			}
			if err := file.Close(); err != nil {
				t.Fatal(err)
			}
			if got := prefixFile(t, root, filepath.Base(file.Name())); got != tc.want {
				t.Errorf("got %q", got)
			}
		})
	}
}

func TestDownloadStallAndCancel(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	root := t.TempDir()
	file, err := os.CreateTemp(root, "part")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	for _, want := range []error{errDownloadStalled, context.Canceled} {
		retry, err := downloadAttempt(ctx, PackageDescriptor{URL: server.URL, Size: 1}, root, file, 0, func(string, int64, int64) {}, 50*time.Millisecond)
		if !errors.Is(err, want) || retry != (want == errDownloadStalled) {
			t.Errorf("retry %v error %v", retry, err)
		}
		cancel()
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestPartProtection(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	d := PackageDescriptor{SHA256: strings.Repeat("a", 64), Size: 3}
	downloads, file, err := openPart(root, d, true)
	if err != nil {
		t.Fatal(err)
	}
	part := file.Name()
	if _, err := file.WriteString("abc"); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(file.Close(), downloads.Close()); err != nil {
		t.Fatal(err)
	}
	refuse := func() {
		if _, _, err := openPart(root, d, true); !errors.Is(err, os.ErrPermission) {
			t.Fatal(err)
		}
	}
	for path, mode := range map[string]os.FileMode{root: 0700, filepath.Dir(part): 0700, part: 0600} {
		extra := os.FileMode(0044)
		if path == root {
			extra = 0022
		}
		if err := os.Chmod(path, mode|extra); err != nil {
			t.Fatal(err)
		}
		refuse()
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	other := filepath.Join(root, "other")
	if err := os.Link(part, other); err != nil {
		t.Fatal(err)
	}
	refuse()
	if err := os.Remove(part); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, part); err != nil {
		t.Fatal(err)
	}
	refuse()
	if prefixFile(t, root, "other") != "abc" {
		t.Fatal("external data modified")
	}
}

func TestVerifyPinnedHandle(t *testing.T) {
	root := t.TempDir()
	file, err := os.CreateTemp(root, "part")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString("abc"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(file.Name(), filepath.Join(root, "moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file.Name(), []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	d := PackageDescriptor{SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("abc"))), Size: 3}
	if err := verifyPackage(t.Context(), file, d, func(string, int64, int64) {}); err != nil {
		t.Fatal(err)
	}
	d.Size++
	if err := verifyPackage(t.Context(), file, d, func(string, int64, int64) {}); !errors.Is(err, errPackageMismatch) {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := checkSpace(root, 1<<62, 1<<62); err == nil || !strings.HasPrefix(err.Error(), "磁盘空间不足：") {
		t.Fatal(err)
	}
}

func TestOversizeAndFailedResume(t *testing.T) {
	root := t.TempDir()
	f, err := os.CreateTemp(root, "part")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(1 << 20); err != nil {
		t.Fatal(err)
	}
	d := PackageDescriptor{Size: 5}
	if err := verifyPackage(t.Context(), f, d, func(_ string, n, total int64) {
		if n > total {
			t.Errorf("unbounded verify %d", n)
		}
	}); !errors.Is(err, errPackageMismatch) {
		t.Fatal(err)
	}
	if err := f.Truncate(2); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	d.URL = server.URL
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	err = downloadPackage(t.Context(), d, root, f, func(string, int64, int64) {}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "已保留已下载进度，可稍后继续准备。") {
		t.Errorf("404: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestPausedPartLastFrame(t *testing.T) {
	for _, phase := range []string{"reading", "backoff"} {
		t.Run(phase, func(t *testing.T) {
			root := t.TempDir()
			if err := os.Chmod(root, 0700); err != nil {
				t.Fatal(err)
			}
			file, err := os.CreateTemp(root, "part")
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			synctest.Test(t, func(t *testing.T) {
				client, server := net.Pipe()
				defer server.Close()
				transport := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) { return client, nil }}
				old := packageClient
				packageClient = &http.Client{Transport: transport}
				defer func() { packageClient = old; transport.CloseIdleConnections() }()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var done, total int64
				result := make(chan error, 1)
				go func() {
					result <- downloadPackage(ctx, PackageDescriptor{URL: "http://localhost/part", Size: 100}, root, file, func(_ string, n, size int64) { done, total = n, size }, nil, nil)
				}()
				if _, err := http.ReadRequest(bufio.NewReader(server)); err != nil {
					t.Fatal(err)
				}
				if _, err := io.WriteString(server, "HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\npartial"); err != nil {
					t.Fatal(err)
				}
				if phase == "backoff" {
					server.Close()
				}
				// With virtual time stopped, the worker is blocked in the next
				// HTTP read or in the retry timer after EOF and Sync.
				synctest.Wait()
				info, err := file.Stat()
				if err != nil || info.Size() != 7 {
					t.Fatal(info, err)
				}
				if phase == "reading" && done != 0 || phase == "backoff" && done != 7 {
					t.Fatalf("unexpected progress before cancel: %d", done)
				}
				cancel()
				if err := <-result; !errors.Is(err, context.Canceled) || done != 7 || total != 100 {
					t.Fatalf("paused %d/%d: %v", done, total, err)
				}
			})
		})
	}
}

func TestDownloadBudget(t *testing.T) {
	var count atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		w.WriteHeader(416)
	}))
	defer server.Close()
	root := t.TempDir()
	file, err := os.CreateTemp(root, "part")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	err = downloadPackage(t.Context(), PackageDescriptor{URL: server.URL, Size: 5}, root, file, func(string, int64, int64) {}, nil, nil)
	if err == nil || count.Load() != 4 || !strings.Contains(err.Error(), "已保留已下载进度") {
		t.Errorf("requests=%d error=%v", count.Load(), err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}
