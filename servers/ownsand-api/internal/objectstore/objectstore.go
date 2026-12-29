// SPDX-License-Identifier: FSL-1.1-ALv2

// Package objectstore signs URLs for snapshot export parts and lists and
// deletes object prefixes in Cloudflare R2 through its S3-compatible API. The
// signer is pluggable: tests use Memory. The owning contract is the Storage
// section of docs/servers-ownsand-api-foundation.md.
package objectstore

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
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Object is one listed object: its key and its size in bytes.
type Object struct {
	Key  string
	Size int64
}

// ErrSweepBudget indicates that DeletePrefix used its listing budget and
// could delete objects from complete pages only.
var ErrSweepBudget = fmt.Errorf("objectstore: sweep listing budget exhausted: %w", context.DeadlineExceeded)

// Store issues signed URLs, lists prefixes and deletes them.
type Store interface {
	// PresignPut returns a signed upload URL of key that expires after ttl.
	PresignPut(key string, ttl time.Duration) (string, time.Time, error)
	// PresignGet returns a signed download URL of key.
	PresignGet(key string, ttl time.Duration) (string, time.Time, error)
	// ListPrefix returns every object whose key starts with prefix, with its
	// size, in key order. It returns an error, never a partial list, when
	// the store cannot deliver the complete listing.
	ListPrefix(ctx context.Context, prefix string) ([]Object, error)
	// DeletePrefix deletes objects whose keys start with prefix. It returns
	// the number of confirmed deletions and reports incomplete sweeps as errors.
	DeletePrefix(ctx context.Context, prefix string) (int, error)
}

// R2 is an S3 SigV4 client of one bucket. Signed URLs use path-style
// addressing: <endpoint>/<bucket>/<key>.
type R2 struct {
	Endpoint        string
	Bucket          string
	AccessKeyID     string
	SecretAccessKey string
	// Region is `auto` for R2.
	Region string
	Client *http.Client
	Now    func() time.Time
}

const (
	service       = "s3"
	algorithm     = "AWS4-HMAC-SHA256"
	unsignedBody  = "UNSIGNED-PAYLOAD"
	amzDateFormat = "20060102T150405Z"
	minPresignTTL = time.Second
	maxPresignTTL = 7 * 24 * time.Hour
)

func (r *R2) now() time.Time {
	if r.Now != nil {
		return r.Now().UTC()
	}
	return time.Now().UTC()
}

func (r *R2) region() string {
	if r.Region == "" {
		return "auto"
	}
	return r.Region
}

// uriEncode encodes a string as SigV4 requires: unreserved characters stay,
// everything else is percent-encoded; slashes stay in paths.
func uriEncode(s string, path bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case 'A' <= c && c <= 'Z', 'a' <= c && c <= 'z', '0' <= c && c <= '9', c == '-', c == '_', c == '.', c == '~':
			b.WriteByte(c)
		case c == '/' && path:
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func canonicalQuery(q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		vals := append([]string(nil), q[k]...)
		sort.Strings(vals)
		for _, v := range vals {
			parts = append(parts, uriEncode(k, false)+"="+uriEncode(v, false))
		}
	}
	return strings.Join(parts, "&")
}

func hmacSHA256(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (r *R2) signingKey(date string) []byte {
	k := hmacSHA256([]byte("AWS4"+r.SecretAccessKey), date)
	k = hmacSHA256(k, r.region())
	k = hmacSHA256(k, service)
	return hmacSHA256(k, "aws4_request")
}

func (r *R2) objectURL(key string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSuffix(r.Endpoint, "/"))
	if err != nil {
		return nil, err
	}
	// An empty bucket means a virtual-hosted endpoint whose host names the
	// bucket.
	if r.Bucket == "" {
		u.Path = "/" + key
	} else {
		u.Path = "/" + r.Bucket + "/" + key
	}
	u.RawPath = uriEncode(u.Path, true)
	return u, nil
}

// presign builds a query-string signed URL (SigV4 with UNSIGNED-PAYLOAD and
// only the host header signed). The returned expiry is derived from the signed
// X-Amz-Date and X-Amz-Expires values, so it matches what the storage service
// enforces even when the clock has a fractional second.
func (r *R2) presign(method, key string, ttl time.Duration, now time.Time) (string, time.Time, error) {
	if ttl < minPresignTTL || ttl > maxPresignTTL {
		return "", time.Time{}, errors.New("objectstore: invalid signed URL lifetime")
	}
	u, err := r.objectURL(key)
	if err != nil {
		return "", time.Time{}, err
	}
	// X-Amz-Date has one-second resolution and X-Amz-Expires counts whole
	// seconds, so truncate both before computing the expiry.
	signedAt := now.UTC().Truncate(time.Second)
	expires := int64(ttl / time.Second)
	amzDate := signedAt.Format(amzDateFormat)
	date := amzDate[:8]
	scope := date + "/" + r.region() + "/" + service + "/aws4_request"
	q := url.Values{}
	q.Set("X-Amz-Algorithm", algorithm)
	q.Set("X-Amz-Credential", r.AccessKeyID+"/"+scope)
	q.Set("X-Amz-Date", amzDate)
	q.Set("X-Amz-Expires", fmt.Sprint(expires))
	q.Set("X-Amz-SignedHeaders", "host")
	canonical := strings.Join([]string{method, u.RawPath, canonicalQuery(q), "host:" + u.Host + "\n", "host", unsignedBody}, "\n")
	toSign := strings.Join([]string{algorithm, amzDate, scope, sha256Hex([]byte(canonical))}, "\n")
	q.Set("X-Amz-Signature", hex.EncodeToString(hmacSHA256(r.signingKey(date), toSign)))
	u.RawQuery = canonicalQuery(q)
	return u.String(), signedAt.Add(time.Duration(expires) * time.Second), nil
}

// PresignPut implements Store.
func (r *R2) PresignPut(key string, ttl time.Duration) (string, time.Time, error) {
	return r.presign(http.MethodPut, key, ttl, r.now())
}

// PresignGet implements Store.
func (r *R2) PresignGet(key string, ttl time.Duration) (string, time.Time, error) {
	return r.presign(http.MethodGet, key, ttl, r.now())
}

// do sends a header-signed request without a body.
func (r *R2) do(ctx context.Context, method string, u *url.URL) (*http.Response, error) {
	now := r.now()
	amzDate := now.Format(amzDateFormat)
	date := amzDate[:8]
	scope := date + "/" + r.region() + "/" + service + "/aws4_request"
	payloadHash := sha256Hex(nil)
	if u.RawPath == "" {
		u.RawPath = uriEncode(u.Path, true)
	}
	canonicalHeaders := "host:" + u.Host + "\nx-amz-content-sha256:" + payloadHash + "\nx-amz-date:" + amzDate + "\n"
	signed := "host;x-amz-content-sha256;x-amz-date"
	canonical := strings.Join([]string{method, u.RawPath, canonicalQuery(u.Query()), canonicalHeaders, signed, payloadHash}, "\n")
	toSign := strings.Join([]string{algorithm, amzDate, scope, sha256Hex([]byte(canonical))}, "\n")
	signature := hex.EncodeToString(hmacSHA256(r.signingKey(date), toSign))
	u.RawQuery = canonicalQuery(u.Query())
	req, err := http.NewRequestWithContext(ctx, method, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("x-amz-date", amzDate)
	req.Header.Set("x-amz-content-sha256", payloadHash)
	req.Header.Set("Authorization", fmt.Sprintf("%s Credential=%s/%s, SignedHeaders=%s, Signature=%s", algorithm, r.AccessKeyID, scope, signed, signature))
	client := r.Client
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	if method == http.MethodDelete {
		// Only the direct response to the signed DeleteObject confirms a
		// deletion. net/http turns a DELETE into a GET after a 301, 302 or
		// 303, and the success status of that read would pass as a deletion.
		// Return every redirect response to the caller instead of following
		// it. The copy leaves a supplied client unchanged.
		direct := *client
		direct.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		client = &direct
	}
	return client.Do(req)
}

type listResult struct {
	XMLName  xml.Name `xml:"ListBucketResult"`
	Contents []struct {
		Key string `xml:"Key"`
		// Size is decoded as text so that an empty element is not mistaken
		// for the number 0.
		Size *string `xml:"Size"`
	} `xml:"Contents"`
	// IsTruncated is decoded as text so that an empty element is not
	// mistaken for false.
	IsTruncated           *string `xml:"IsTruncated"`
	NextContinuationToken string  `xml:"NextContinuationToken"`
}

// maxListBodyBytes is the largest ListObjectsV2 response page accepted.
const maxListBodyBytes = 16 << 20

// decodeListResult decodes exactly one ListBucketResult document. Only an XML
// declaration, a directive, comments and whitespace may precede the root
// element, and only whitespace and comments may follow it.
func decodeListResult(body []byte) (listResult, error) {
	var list listResult
	dec := xml.NewDecoder(bytes.NewReader(body))
	// xml.Decoder.Decode skips every token before the first start element,
	// including non-whitespace character data and ordinary processing
	// instructions. Walk the prologue explicitly
	// so that such content fails the listing.
	for {
		tok, err := dec.Token()
		if err != nil {
			return listResult{}, err
		}
		if start, ok := tok.(xml.StartElement); ok {
			if err := dec.DecodeElement(&list, &start); err != nil {
				return listResult{}, err
			}
			break
		}
		switch t := tok.(type) {
		case xml.CharData:
			if len(bytes.TrimSpace(t)) != 0 {
				return listResult{}, errors.New("objectstore: unexpected content before the list response")
			}
		case xml.ProcInst:
			// encoding/xml reports the XML declaration as a ProcInst with
			// the target "xml"; any other processing instruction is not
			// allowed before the root element.
			if t.Target != "xml" {
				return listResult{}, errors.New("objectstore: unexpected content before the list response")
			}
		}
	}
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return list, nil
		}
		if err != nil {
			return listResult{}, err
		}
		switch t := tok.(type) {
		case xml.Comment:
		case xml.CharData:
			if len(bytes.TrimSpace(t)) != 0 {
				return listResult{}, errors.New("objectstore: unexpected content after the list response")
			}
		default:
			return listResult{}, errors.New("objectstore: unexpected content after the list response")
		}
	}
}

// ListPrefix lists the objects under prefix (ListObjectsV2, following the
// continuation tokens) and implements Store. An invalid page fails the entire
// listing, and so does a context that ends while the final page is processed.
func (r *R2) ListPrefix(ctx context.Context, prefix string) ([]Object, error) {
	objects, err := r.listPrefix(ctx, prefix)
	if err != nil {
		return nil, err
	}
	return objects, nil
}

// listPrefix can also return complete pages read before a request or listing
// context expired. DeletePrefix uses them only when its listing budget ends.
func (r *R2) listPrefix(ctx context.Context, prefix string) ([]Object, error) {
	var objects []Object
	seenTokens := make(map[string]struct{})
	token := ""
	for {
		u, err := url.Parse(strings.TrimSuffix(r.Endpoint, "/") + "/" + r.Bucket)
		if err != nil {
			return nil, err
		}
		q := url.Values{"list-type": {"2"}, "prefix": {prefix}}
		if token != "" {
			q.Set("continuation-token", token)
		}
		u.RawQuery = q.Encode()
		resp, err := r.do(ctx, http.MethodGet, u)
		if err != nil {
			return objects, err
		}
		// Read one byte more than the limit so an oversized page is detected
		// instead of being silently truncated.
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxListBodyBytes+1))
		_ = resp.Body.Close()
		if err != nil {
			return objects, err
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("objectstore: list status %d", resp.StatusCode)
		}
		if len(body) > maxListBodyBytes {
			return nil, fmt.Errorf("objectstore: list response exceeds %d bytes", maxListBodyBytes)
		}
		list, err := decodeListResult(body)
		if err != nil {
			return nil, err
		}
		truncated := false
		if list.IsTruncated != nil {
			truncated, err = strconv.ParseBool(strings.TrimSpace(*list.IsTruncated))
			if err != nil {
				return nil, fmt.Errorf("objectstore: invalid IsTruncated %q", *list.IsTruncated)
			}
		}
		withPage := objects
		for _, obj := range list.Contents {
			if obj.Key == "" {
				return nil, errors.New("objectstore: listed object has an empty Key")
			}
			// Never trust the provider to honor the prefix filter:
			// DeletePrefix deletes every listed key.
			if !strings.HasPrefix(obj.Key, prefix) {
				return nil, errors.New("objectstore: listed object key is outside the requested prefix")
			}
			if obj.Size == nil {
				return nil, errors.New("objectstore: listed object missing Size")
			}
			size, err := strconv.ParseInt(strings.TrimSpace(*obj.Size), 10, 64)
			if err != nil {
				return nil, fmt.Errorf("objectstore: listed object has an invalid Size %q", *obj.Size)
			}
			if size < 0 {
				return nil, errors.New("objectstore: listed object has a negative Size")
			}
			withPage = append(withPage, Object{Key: obj.Key, Size: size})
		}
		next := list.NextContinuationToken
		if !truncated && next != "" {
			return nil, errors.New("objectstore: continuation token on a list page without IsTruncated=true")
		}
		if truncated && next == "" {
			return nil, errors.New("objectstore: truncated list without a continuation token")
		}
		if _, seen := seenTokens[next]; seen {
			return nil, errors.New("objectstore: repeated list continuation token")
		}
		// A deadline can expire during local processing after the request
		// finishes. Include the page only after applying all its checks.
		if err := ctx.Err(); err != nil {
			return objects, fmt.Errorf("objectstore: list canceled before the page was applied: %w", err)
		}
		objects = withPage
		if !truncated {
			return objects, nil
		}
		seenTokens[next] = struct{}{}
		token = next
	}
}

// DeletePrefix deletes listed objects one by one. It counts every confirmed
// deletion, including 404, and requires a complete listing for success.
func (r *R2) DeletePrefix(ctx context.Context, prefix string) (int, error) {
	listCtx := ctx
	cancel := func() {}
	if deadline, ok := ctx.Deadline(); ok {
		// Reserve time for deletes so a listing with many pages cannot
		// repeatedly use the whole sweep budget without removing any objects.
		listCtx, cancel = context.WithTimeout(ctx, time.Until(deadline)/2)
	}
	objects, listErr := r.listPrefix(listCtx, prefix)
	listBudgetEnded := errors.Is(listErr, context.DeadlineExceeded) && listCtx.Err() == context.DeadlineExceeded && ctx.Err() == nil
	cancel()
	if listErr != nil && !listBudgetEnded {
		return 0, listErr
	}
	for deleted, obj := range objects {
		if err := ctx.Err(); err != nil {
			return deleted, err
		}
		ou, err := r.objectURL(obj.Key)
		if err != nil {
			return deleted, err
		}
		resp, err := r.do(ctx, http.MethodDelete, ou)
		if err != nil {
			return deleted, err
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNotFound {
			return deleted, fmt.Errorf("objectstore: delete status %d", resp.StatusCode)
		}
	}
	if listBudgetEnded {
		return len(objects), ErrSweepBudget
	}
	return len(objects), nil
}

// Memory is an in-memory Store for tests. Signed URLs have the form
// memory://<method>/<key>?expires=<unix>.
type Memory struct {
	mu      sync.Mutex
	Objects map[string][]byte
	// Deleted records every DeletePrefix call.
	Deleted []string
	// Sizes holds the size of an object that PutSized added without
	// content; Objects holds the others.
	Sizes map[string]int64
	// Fail makes DeletePrefix fail while it is set.
	Fail error
	// ListFail makes ListPrefix fail while it is set.
	ListFail error
	// Lists records every ListPrefix call.
	Lists []string
	Now   func() time.Time
}

// NewMemory returns an empty store.
func NewMemory(now func() time.Time) *Memory {
	if now == nil {
		now = time.Now
	}
	return &Memory{Objects: map[string][]byte{}, Sizes: map[string]int64{}, Now: now}
}

func (m *Memory) sign(method, key string, ttl time.Duration) (string, time.Time, error) {
	exp := m.Now().Add(ttl)
	return fmt.Sprintf("memory://%s/%s?expires=%d", method, key, exp.Unix()), exp, nil
}

// PresignPut implements Store.
func (m *Memory) PresignPut(key string, ttl time.Duration) (string, time.Time, error) {
	return m.sign(http.MethodPut, key, ttl)
}

// PresignGet implements Store.
func (m *Memory) PresignGet(key string, ttl time.Duration) (string, time.Time, error) {
	return m.sign(http.MethodGet, key, ttl)
}

// DeletePrefix implements Store.
func (m *Memory) DeletePrefix(ctx context.Context, prefix string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if m.Fail != nil {
		return 0, m.Fail
	}
	m.Deleted = append(m.Deleted, prefix)
	deleted := 0
	for k := range m.Objects {
		if strings.HasPrefix(k, prefix) {
			delete(m.Objects, k)
			deleted++
		}
	}
	for k := range m.Sizes {
		if strings.HasPrefix(k, prefix) {
			delete(m.Sizes, k)
			deleted++
		}
	}
	return deleted, nil
}

// ListPrefix implements Store.
func (m *Memory) ListPrefix(_ context.Context, prefix string) ([]Object, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Lists = append(m.Lists, prefix)
	if m.ListFail != nil {
		return nil, m.ListFail
	}
	var out []Object
	for k, v := range m.Objects {
		if strings.HasPrefix(k, prefix) {
			out = append(out, Object{Key: k, Size: int64(len(v))})
		}
	}
	for k, size := range m.Sizes {
		if strings.HasPrefix(k, prefix) {
			out = append(out, Object{Key: k, Size: size})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

// PutObject adds or replaces the object key with data.
func (m *Memory) PutObject(key string, data []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.Sizes, key)
	m.Objects[key] = data
}

// PutSized adds or replaces the object key with an object of size bytes
// that the store does not keep in memory.
func (m *Memory) PutSized(key string, size int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.Objects, key)
	m.Sizes[key] = size
}

// RemoveObject deletes the object key, if any.
func (m *Memory) RemoveObject(key string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.Objects, key)
	delete(m.Sizes, key)
}

// ListCalls returns the number of ListPrefix calls so far.
func (m *Memory) ListCalls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.Lists)
}

// SetListFail sets or clears the ListPrefix failure.
func (m *Memory) SetListFail(err error) {
	m.mu.Lock()
	m.ListFail = err
	m.mu.Unlock()
}

// DeletedPrefixes returns a copy of the recorded DeletePrefix calls.
func (m *Memory) DeletedPrefixes() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.Deleted...)
}

// SetFail sets or clears the DeletePrefix failure.
func (m *Memory) SetFail(err error) {
	m.mu.Lock()
	m.Fail = err
	m.mu.Unlock()
}
