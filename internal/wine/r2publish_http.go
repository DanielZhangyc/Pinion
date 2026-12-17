package wine

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

const partSize = 32 << 20
const immutableCache = "public, max-age=31536000, immutable"
const stableCache = "public, max-age=60, must-revalidate"

type r2Client struct {
	endpoint, bucket, prefix, public, access, secret string
	client                                           http.Client
}

func escapeS3(value string) string {
	return strings.ReplaceAll(url.QueryEscape(value), "+", "%20")
}

func s3URI(path string, query url.Values) string {
	parts := strings.Split(path, "/")
	for i, s := range parts {
		parts[i] = escapeS3(s)
	}
	uri := strings.Join(parts, "/")
	var fields []string
	for k, values := range query {
		for _, v := range values {
			fields = append(fields, escapeS3(k)+"="+escapeS3(v))
		}
	}
	if len(fields) > 0 {
		slices.Sort(fields)
		uri += "?" + strings.Join(fields, "&")
	}
	return uri
}

func mac256(key []byte, value string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(value))
	return m.Sum(nil)
}

func (c *r2Client) sign(req *http.Request, stamp time.Time, body []byte) {
	date := stamp.UTC().Format("20060102T150405Z")
	digest := fmt.Sprintf("%x", sha256.Sum256(body))
	req.Header.Set("X-Amz-Date", date)
	req.Header.Set("X-Amz-Content-Sha256", digest)
	names := []string{"host"}
	for name := range req.Header {
		names = append(names, strings.ToLower(name))
	}
	slices.Sort(names)
	var canonical strings.Builder
	for _, name := range names {
		value := req.Header.Get(name)
		if name == "host" {
			value = req.URL.Host
		}
		fmt.Fprintf(&canonical, "%s:%s\n", name, strings.Join(strings.Fields(value), " "))
	}
	signed := strings.Join(names, ";")
	request := strings.Join([]string{req.Method, req.URL.EscapedPath(), req.URL.RawQuery, canonical.String(), signed, digest}, "\n")
	scope := date[:8] + "/auto/s3/aws4_request"
	key := []byte("AWS4" + c.secret)
	for _, s := range strings.Split(scope, "/") {
		key = mac256(key, s)
	}
	signature := mac256(key, fmt.Sprintf("AWS4-HMAC-SHA256\n%s\n%s\n%x", date, scope, sha256.Sum256([]byte(request))))
	req.Header.Set("Authorization", fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%x", c.access, scope, signed, signature))
}

func (c *r2Client) request(ctx context.Context, method, key string, query url.Values, headers http.Header, body []byte, public bool) (*http.Response, error) {
	path := "/" + c.prefix + "/" + key
	raw := c.endpoint + s3URI("/"+c.bucket+path, query)
	if public {
		raw = c.public + s3URI(path, nil)
	}
	req, err := http.NewRequestWithContext(ctx, method, raw, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("invalid R2 request")
	}
	if headers != nil {
		req.Header = headers.Clone()
	}
	req.Header.Set("Accept-Encoding", "identity")
	if !public {
		c.sign(req, time.Now(), body)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("R2 transport failure")
	}
	if len(resp.Header.Values("Content-Encoding")) != 0 || (resp.StatusCode >= 300 && resp.StatusCode < 400) {
		resp.Body.Close()
		return nil, errors.New("R2 redirect or transformed response")
	}
	return resp, nil
}

func readR2(resp *http.Response, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if errors.Join(err, resp.Body.Close()) != nil || int64(len(data)) > limit {
		return nil, errors.New("invalid R2 response body")
	}
	return data, nil
}

func strongETag(h http.Header) (string, error) {
	s := h.Get("ETag")
	if len(h.Values("ETag")) != 1 || len(s) < 3 || s[0] != '"' || s[len(s)-1] != '"' {
		return "", errors.New("missing or weak R2 ETag")
	}
	for _, b := range []byte(s[1 : len(s)-1]) {
		if b == '"' || b <= 32 || b == 127 {
			return "", errors.New("invalid R2 ETag")
		}
	}
	return s, nil
}

type r2Archive struct {
	key, file, hash string
	size            int64
	meta            http.Header
}

func (c *r2Client) checkArchive(ctx context.Context, a r2Archive, public bool) error {
	if !public {
		resp, err := c.request(ctx, "HEAD", a.key, nil, nil, nil, false)
		if err != nil {
			return err
		}
		if resp.Body.Close() != nil || resp.StatusCode != 200 || resp.ContentLength != a.size {
			return errors.New("R2 object size conflict")
		}
		for name := range a.meta {
			if resp.Header.Get(name) != a.meta.Get(name) {
				return errors.New("R2 object metadata conflict")
			}
		}
	}
	resp, err := c.request(ctx, "GET", a.key, nil, nil, nil, public)
	if err != nil {
		return err
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		return fmt.Errorf("archive GET HTTP %d", resp.StatusCode)
	}
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(resp.Body, a.size+1))
	if errors.Join(err, resp.Body.Close()) != nil || n != a.size || hex.EncodeToString(hash.Sum(nil)) != a.hash {
		return errors.New("archive GET digest mismatch")
	}
	if !public {
		return nil
	}
	start := a.size / 2
	end := min(start+65535, a.size-1)
	if start == 0 {
		return errors.New("archive too small for Range")
	}
	want := make([]byte, end-start+1)
	file, err := os.Open(a.file)
	if err != nil {
		return err
	}
	_, err = file.ReadAt(want, start)
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	resp, err = c.request(ctx, "GET", a.key, nil, http.Header{"Range": {fmt.Sprintf("bytes=%d-%d", start, end)}}, nil, true)
	if err != nil {
		return err
	}
	got, err := readR2(resp, int64(len(want)))
	if err != nil || resp.StatusCode != 206 || resp.ContentLength != int64(len(want)) || resp.Header.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", start, end, a.size) || !bytes.Equal(got, want) {
		return errors.New("archive Range validation failed")
	}
	return nil
}

type completeUpload struct {
	XMLName xml.Name     `xml:"CompleteMultipartUpload"`
	Parts   []uploadPart `xml:"Part"`
}
type uploadPart struct {
	PartNumber int
	ETag       string
}

func (c *r2Client) upload(ctx context.Context, a r2Archive) (resultErr error) {
	if a.size <= 0 || a.size > int64(partSize)*10000 {
		return errors.New("invalid multipart size")
	}
	file, err := os.Open(a.file)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, file.Close()) }()
	var id string
	if a.size > partSize {
		resp, err := c.request(ctx, "POST", a.key, url.Values{"uploads": {""}}, a.meta, nil, false)
		if err != nil {
			return err
		}
		data, err := readR2(resp, 1<<20)
		var init struct {
			XMLName  xml.Name `xml:"InitiateMultipartUploadResult"`
			UploadID string   `xml:"UploadId"`
		}
		if err != nil || resp.StatusCode != 200 || xml.Unmarshal(data, &init) != nil || init.UploadID == "" {
			return errors.New("R2 multipart initiation failed")
		}
		id = init.UploadID
		defer func() {
			if id == "" {
				return
			}
			abort, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			res, err := c.request(abort, "DELETE", a.key, url.Values{"uploadId": {id}}, nil, nil, false)
			if err == nil {
				err = res.Body.Close()
				if res.StatusCode != 204 && res.StatusCode != 404 {
					err = errors.New("R2 abort failed")
				}
			}
			resultErr = errors.Join(resultErr, err)
		}()
	}
	var parts completeUpload
	hash := sha256.New()
	for remaining := a.size; remaining > 0; {
		body := make([]byte, min(remaining, int64(partSize)))
		if _, err := io.ReadFull(file, body); err != nil {
			return err
		}
		hash.Write(body)
		remaining -= int64(len(body))
		if remaining == 0 && hex.EncodeToString(hash.Sum(nil)) != a.hash {
			return errPackageMismatch
		}
		if id == "" {
			h := a.meta.Clone()
			h.Set("If-None-Match", "*")
			_, err := c.finish(ctx, a, "PUT", nil, h, body)
			return err
		}
		number := len(parts.Parts) + 1
		res, err := c.request(ctx, "PUT", a.key, url.Values{"uploadId": {id}, "partNumber": {strconv.Itoa(number)}}, nil, body, false)
		if err != nil {
			return err
		}
		tag, err := strongETag(res.Header)
		if errors.Join(err, res.Body.Close()) != nil || res.StatusCode != 200 {
			return errors.New("R2 part upload failed")
		}
		parts.Parts = append(parts.Parts, uploadPart{number, tag})
	}
	body, err := xml.Marshal(parts)
	if err != nil {
		return err
	}
	h := http.Header{"If-None-Match": {"*"}, "Content-Type": {"application/xml"}}
	committed, err := c.finish(ctx, a, "POST", url.Values{"uploadId": {id}}, h, body)
	if committed {
		id = ""
	}
	return err
}

func r2ErrorResponse(data []byte) bool {
	var failure struct {
		XMLName xml.Name `xml:"Error"`
	}
	return xml.Unmarshal(data, &failure) == nil
}

// A reconciled object may belong to a competing writer. Only a confirmed
// completion releases our own upload ID without an abort.
func (c *r2Client) finish(ctx context.Context, a r2Archive, method string, q url.Values, h http.Header, body []byte) (bool, error) {
	resp, err := c.request(ctx, method, a.key, q, h, body, false)
	if err == nil {
		data, readErr := readR2(resp, 1<<20)
		if resp.StatusCode == 200 && readErr == nil {
			if method == "PUT" && len(data) == 0 {
				return true, nil
			}
			var result struct {
				XMLName xml.Name `xml:"CompleteMultipartUploadResult"`
				ETag    string
			}
			if method == "POST" && xml.Unmarshal(data, &result) == nil && result.ETag != "" {
				return true, nil
			}
			if r2ErrorResponse(data) {
				return false, errors.New("R2 write rejected in HTTP 200 response")
			}
		}
		if resp.StatusCode != 200 && resp.StatusCode < 500 && resp.StatusCode != 412 && resp.StatusCode != 409 && resp.StatusCode != 408 && readErr == nil {
			return false, fmt.Errorf("R2 write HTTP %d", resp.StatusCode)
		}
	}
	return false, c.checkArchive(ctx, a, false)
}
