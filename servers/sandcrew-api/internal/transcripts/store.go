// SPDX-License-Identifier: FSL-1.1-ALv2

// Package transcripts manages protobuf JSON lines in private R2 objects.
package transcripts

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type ObjectStore interface {
	PutObject(context.Context, string, []byte) error
	GetObject(context.Context, string) ([]byte, error)
	DeleteObject(context.Context, string) error
}

type R2Store struct {
	Endpoint, Bucket, AccessKeyID, SecretAccessKey string
	Client                                         *http.Client
}

func (s *R2Store) PutObject(ctx context.Context, key string, data []byte) error {
	_, err := s.do(ctx, http.MethodPut, key, data)
	return err
}
func (s *R2Store) GetObject(ctx context.Context, key string) ([]byte, error) {
	return s.do(ctx, http.MethodGet, key, nil)
}
func (s *R2Store) DeleteObject(ctx context.Context, key string) error {
	_, err := s.do(ctx, http.MethodDelete, key, nil)
	return err
}

func digest(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }
func mac(key []byte, text string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(text))
	return h.Sum(nil)
}

// S3 canonical paths preserve slashes and escape every other reserved byte.
func escape(path string) string {
	var b strings.Builder
	for i := 0; i < len(path); i++ {
		c := path[i]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.IndexByte("-_.~/", c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}
func (s *R2Store) sign(req *http.Request, data []byte, now time.Time) {
	const algorithm = "AWS4-HMAC-SHA256"
	const signed = "host;x-amz-content-sha256;x-amz-date"
	stamp := now.UTC().Format("20060102T150405Z")
	date := stamp[:8]
	scope := date + "/auto/s3/aws4_request"
	hash := digest(data)
	headers := "host:" + req.URL.Host + "\nx-amz-content-sha256:" + hash + "\nx-amz-date:" + stamp + "\n"
	canonical := strings.Join([]string{req.Method, req.URL.EscapedPath(), "", headers, signed, hash}, "\n")
	message := strings.Join([]string{algorithm, stamp, scope, digest([]byte(canonical))}, "\n")
	key := []byte("AWS4" + s.SecretAccessKey)
	for _, part := range strings.Split(scope, "/") {
		key = mac(key, part)
	}
	req.Header.Set("X-Amz-Date", stamp)
	req.Header.Set("X-Amz-Content-Sha256", hash)
	req.Header.Set("Authorization", fmt.Sprintf("%s Credential=%s/%s, SignedHeaders=%s, Signature=%x", algorithm, s.AccessKeyID, scope, signed, mac(key, message)))
}
func (s *R2Store) do(ctx context.Context, method, key string, data []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	endpoint := strings.TrimSuffix(s.Endpoint, "/") + escape("/"+s.Bucket+"/"+key)
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(data))
	if err != nil {
		return nil, errors.New("invalid R2 request")
	}
	s.sign(req, data, time.Now())
	var client http.Client
	if s.Client != nil {
		client = *s.Client
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("R2 request failed")
	}
	defer res.Body.Close()
	if method == http.MethodDelete && res.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, fmt.Errorf("R2 %s status %d", method, res.StatusCode)
	}
	if method != http.MethodGet {
		return nil, nil
	}
	data, err = io.ReadAll(io.LimitReader(res.Body, maxChunk+1))
	if err != nil || len(data) > maxChunk {
		return nil, errors.New("invalid R2 chunk")
	}
	return data, nil
}
