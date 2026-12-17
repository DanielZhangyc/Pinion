package wine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestR2Signature(t *testing.T) {
	uri := s3URI("/b/a b/☃+~!", url.Values{"uploads": {""}, "uploadId": {"a+b c/=%"}, "partNumber": {"2"}})
	if uri != "/b/a%20b/%E2%98%83%2B~%21?partNumber=2&uploadId=a%2Bb%20c%2F%3D%25&uploads=" {
		t.Fatal(uri)
	}
	req, err := http.NewRequest("POST", "https://example.com"+uri, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("If-None-Match", "*")
	c := r2Client{access: "test", secret: "example"}
	c.sign(req, time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC), nil)
	const headers = "host;if-none-match;x-amz-content-sha256;x-amz-date"
	const empty = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	canonical := "POST\n/b/a%20b/%E2%98%83%2B~%21\npartNumber=2&uploadId=a%2Bb%20c%2F%3D%25&uploads=\nhost:example.com\nif-none-match:*\nx-amz-content-sha256:" + empty + "\nx-amz-date:20261217T120000Z\n\n" + headers + "\n" + empty
	key := mac256(mac256(mac256(mac256([]byte("AWS4example"), "20261217"), "auto"), "s3"), "aws4_request")
	sig := mac256(key, fmt.Sprintf("AWS4-HMAC-SHA256\n20261217T120000Z\n20261217/auto/s3/aws4_request\n%x", sha256.Sum256([]byte(canonical))))
	if req.Header.Get("Authorization") != fmt.Sprintf("AWS4-HMAC-SHA256 Credential=test/20261217/auto/s3/aws4_request, SignedHeaders=%s, Signature=%x", headers, sig) {
		t.Fatal("unexpected signature")
	}
}

func testR2(t *testing.T, handler http.HandlerFunc) *r2Client {
	t.Helper()
	t.Setenv("R2_ACCOUNT_ID", "test")
	t.Setenv("R2_ACCESS_KEY_ID", "accessCanary")
	t.Setenv("R2_SECRET_ACCESS_KEY", "secretCanary")
	t.Setenv("R2_BUCKET", "bucket")
	t.Setenv("R2_PUBLIC_BASE_URL", "https://example.com/")
	t.Setenv("R2_KEY_PREFIX", "/pinion/")
	c, err := newR2Client(false)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	useTestServer(t, server)
	c.client.Transport = packageClient.Transport
	c.endpoint = "https://example.com"
	return c
}

func TestR2Multipart(t *testing.T) {
	testChannel(t)
	file := filepath.Join(t.TempDir(), "body")
	data := make([]byte, partSize+7)
	copy(data[partSize:], "last123")
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"direct", "complete", "error", "cancel", "partFail", "conflict", "exists", "empty", "truncated"} {
		t.Run(mode, func(t *testing.T) {
			size := len(data)
			if mode == "direct" {
				size = partSize
			}
			a := r2Archive{"a b", file, fmt.Sprintf("%x", sha256.Sum256(data[:size])), int64(size), http.Header{}}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var abort, parts, complete atomic.Int32
			var heads, gets atomic.Int32
			reconcile := mode == "exists" || mode == "empty" || mode == "truncated"
			c := testR2(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.EscapedPath() != "/bucket/pinion/a%20b" {
					t.Error("wrong path")
				}
				if r.URL.RawQuery == "uploads=" {
					fmt.Fprint(w, "<InitiateMultipartUploadResult><UploadId>ab+/=%</UploadId></InitiateMultipartUploadResult>")
					return
				}
				if mode != "direct" && r.Method != "HEAD" && r.Method != "GET" && !strings.Contains(r.URL.RawQuery, "uploadId=ab%2B%2F%3D%25") {
					t.Error("uploadId")
				}
				switch r.Method {
				case "DELETE":
					abort.Add(1)
					w.WriteHeader(204)
				case "HEAD":
					heads.Add(1)
					if reconcile {
						w.Header().Set("Content-Length", fmt.Sprint(size))
						return
					}
					w.WriteHeader(404)
				case "GET":
					gets.Add(1)
					w.Write(data)
				case "PUT":
					n, err := io.Copy(io.Discard, r.Body)
					if err != nil {
						t.Error(err)
						return
					}
					if mode == "direct" {
						if n != partSize || r.Header.Get("If-None-Match") != "*" || !strings.Contains(r.Header.Get("Authorization"), "if-none-match") {
							t.Error("direct PUT")
						}
						complete.Add(1)
						return
					}
					i := parts.Add(1)
					if r.URL.Query().Get("partNumber") != fmt.Sprint(i) || (i == 1 && n != partSize) || (i == 2 && n != 7) {
						t.Error("part size or order")
					}
					if mode == "cancel" {
						cancel()
						return
					}
					if mode == "partFail" {
						w.WriteHeader(503)
						return
					}
					w.Header().Set("ETag", fmt.Sprintf("\"tag%d\"", i))
				case "POST":
					complete.Add(1)
					var body completeUpload
					if xml.NewDecoder(r.Body).Decode(&body) != nil || len(body.Parts) != 2 || body.Parts[1].ETag != "\"tag2\"" || r.Header.Get("If-None-Match") != "*" || !strings.Contains(r.Header.Get("Authorization"), "if-none-match") {
						t.Error("complete")
					}
					if mode == "error" {
						fmt.Fprint(w, "<Error><Message>secretCanary</Message></Error>")
						return
					}
					if mode == "empty" {
						return
					}
					if mode == "truncated" {
						fmt.Fprint(w, "<CompleteMultipartUploadResult><ETag>done</ETag>")
						return
					}
					if mode == "conflict" || mode == "exists" {
						w.WriteHeader(412)
						return
					}
					fmt.Fprint(w, "<CompleteMultipartUploadResult><ETag>done</ETag></CompleteMultipartUploadResult>")
				default:
					t.Error(r.Method)
				}
			})
			err := c.upload(ctx, a)
			if mode == "complete" || mode == "direct" {
				if err != nil || abort.Load() != 0 || complete.Load() != 1 {
					t.Fatal(err, abort.Load(), complete.Load())
				}
			} else if reconcile {
				if err != nil || abort.Load() != 1 || heads.Load() != 1 || gets.Load() != 1 || complete.Load() != 1 {
					t.Fatal("expected private reconciliation and abort", err, heads.Load(), gets.Load(), abort.Load())
				}
			} else if err == nil || abort.Load() != 1 || strings.Contains(err.Error(), "Canary") {
				t.Fatal("missing abort or credential leak", abort.Load())
			}
			if mode == "error" && heads.Load() != 0 {
				t.Fatal("explicit error treated as unknown")
			}
			a.size = int64(partSize)*10000 + 1
			if c.upload(ctx, a) == nil {
				t.Fatal("too many parts")
			}
		})
	}
}

func TestR2Reconcile(t *testing.T) {
	testChannel(t)
	data := []byte("original")
	file := filepath.Join(t.TempDir(), "body")
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	a := r2Archive{"key", file, fmt.Sprintf("%x", sha256.Sum256(data)), int64(len(data)), http.Header{"Content-Type": {"application/gzip"}}}
	for _, mode := range []string{"412", "unknown", "wrong", "metadata", "redirect", "range", "hash", "encoding", "ignored"} {
		t.Run(mode, func(t *testing.T) {
			var writes atomic.Int32
			c := testR2(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/leak" {
					t.Error("redirect followed")
					return
				}
				if mode == "redirect" {
					http.Redirect(w, r, "/leak", 302)
					return
				}
				switch r.Method {
				case "PUT":
					writes.Add(1)
					if mode == "unknown" {
						w.WriteHeader(503)
					} else {
						w.WriteHeader(412)
					}
				case "HEAD":
					w.Header().Set("Content-Length", "8")
					if mode != "metadata" {
						w.Header().Set("Content-Type", "application/gzip")
					}
				case "GET":
					body := bytes.Clone(data)
					if mode == "wrong" || mode == "hash" {
						body[0]++
					}
					if mode == "encoding" {
						w.Header().Set("Content-Encoding", "gzip")
					}
					if r.Header.Get("Range") != "" && mode != "ignored" {
						if r.Header.Get("Range") != "bytes=4-7" {
							t.Error("invalid offset")
						}
						w.Header().Set("Content-Range", "bytes 4-7/8")
						w.WriteHeader(206)
						body = body[4:]
						if mode == "range" {
							body[2]++
						}
					}
					w.Write(body)
				}
			})
			var err error
			switch mode {
			case "range", "hash", "encoding", "ignored":
				err = c.checkArchive(t.Context(), a, true)
			default:
				err = c.upload(t.Context(), a)
			}
			if (err == nil) != (mode == "412" || mode == "unknown") || writes.Load() > 1 {
				t.Fatal(err, writes.Load())
			}
		})
	}
}
