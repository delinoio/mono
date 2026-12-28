// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/signer/v4"

	"github.com/delinoio/mono/servers/sandflow-api/internal/api"
)

type r2Archive struct {
	base        string
	credentials aws.Credentials
}

func runArchive() (api.RunArchive, error) {
	endpoint, bucket := setting("R2_ENDPOINT", ""), setting("R2_BUCKET", "")
	id, secret := setting("R2_ACCESS_KEY_ID", ""), setting("R2_SECRET_ACCESS_KEY", "")
	if endpoint == "" && bucket == "" && id == "" && secret == "" {
		return nil, nil
	}
	u, err := url.Parse(endpoint)
	if err != nil || !validURL(endpoint) || u.Path != "" && u.Path != "/" || !regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`).MatchString(bucket) || id == "" || secret == "" {
		return nil, errors.New("invalid run archive settings")
	}
	return &r2Archive{
		base:        strings.TrimSuffix(endpoint, "/") + "/" + bucket + "/",
		credentials: aws.Credentials{AccessKeyID: id, SecretAccessKey: secret},
	}, nil
}

func (a *r2Archive) Put(ctx context.Context, key string, data []byte) error {
	_, err := a.request(ctx, http.MethodPut, key, data, 0)
	return err
}

func (a *r2Archive) Get(ctx context.Context, key string, size int) ([]byte, error) {
	return a.request(ctx, http.MethodGet, key, nil, size)
}

func (a *r2Archive) request(ctx context.Context, method, key string, data []byte, size int) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, a.base+key, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	req.Header.Set("X-Amz-Content-Sha256", hash)
	if err := v4.NewSigner().SignHTTP(ctx, a.credentials, req, hash, "s3", "auto", time.Now().UTC()); err != nil {
		return nil, err
	}
	client := http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, errors.New("run archive request failed")
	}
	if method == http.MethodPut {
		return nil, nil
	}
	return io.ReadAll(io.LimitReader(res.Body, int64(size)+1))
}
