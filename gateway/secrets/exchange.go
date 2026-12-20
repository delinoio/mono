// SPDX-License-Identifier: Apache-2.0

package secrets

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"hash/crc32"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/signer/v4"
)

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

type operation struct {
	method string
	url    string
	target string
	body   any
}

// Operations are derived entirely from the local registry. The client never
// supplies a URL, secret name, provider identity or destination directly.
func (s store) operation(token string) operation {
	op := operation{method: http.MethodGet}
	switch s.Backend {
	case vault:
		op.url = s.Endpoint + "/v1/" + s.Mount + "/data/" + s.Secret
		if token != "" {
			op.method = http.MethodPost
			op.body = map[string]any{"data": map[string]string{s.Field: token}}
		}
	case infisical:
		op.url = s.Endpoint + "/api/v4/secrets/" + s.Secret
		if s.Path == "" {
			s.Path = "/"
		}
		if token == "" {
			q := url.Values{"projectId": {s.Project}, "environment": {s.Environment}, "secretPath": {s.Path}, "includeImports": {"false"}, "expandSecretReferences": {"false"}}
			op.url += "?" + q.Encode()
		} else {
			op.method = http.MethodPatch
			op.body = map[string]string{"projectId": s.Project, "environment": s.Environment, "secretPath": s.Path, "secretValue": token}
		}
	case awsStore:
		op.url = "https://secretsmanager." + s.Region + ".amazonaws.com/"
		op.method = http.MethodPost
		op.target = "secretsmanager.GetSecretValue"
		op.body = map[string]string{"SecretId": s.Secret, "VersionStage": "AWSCURRENT"}
		if token != "" {
			var id [16]byte
			rand.Read(id[:])
			op.target = "secretsmanager.PutSecretValue"
			op.body = map[string]string{"SecretId": s.Secret, "SecretString": token, "ClientRequestToken": hex.EncodeToString(id[:])}
		}
	case google:
		op.url = "https://secretmanager.googleapis.com/v1/projects/" + s.Project + "/secrets/" + s.Secret
		if token == "" {
			op.url += "/versions/latest:access"
		} else {
			op.method = http.MethodPost
			op.url += ":addVersion"
			data := []byte(token)
			op.body = map[string]any{"payload": map[string]any{"data": data, "dataCrc32c": strconv.FormatUint(uint64(crc32.Checksum(data, castagnoli)), 10)}}
		}
	case azure:
		op.url = "https://" + s.Vault + ".vault.azure.net/secrets/" + s.Secret + "?api-version=2025-07-01"
		if token != "" {
			op.method = http.MethodPut
			op.body = map[string]string{"value": token}
		}
	}
	return op
}

func (s store) request(ctx context.Context, token string) (*http.Request, error) {
	op := s.operation(token)
	var raw []byte
	if op.body != nil {
		var err error
		raw, err = json.Marshal(op.body)
		if err != nil {
			return nil, ErrInvalid
		}
	}
	req, err := http.NewRequestWithContext(ctx, op.method, op.url, bytes.NewReader(raw))
	if err != nil {
		return nil, ErrInvalid
	}
	req.GetBody = nil
	if len(raw) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	auth := os.Getenv(s.TokenEnv)
	if (s.TokenEnv != "" && !validValue(auth)) || (s.TokenEnv == "" && s.Backend != awsStore) {
		return nil, ErrInvalid
	}
	switch s.Backend {
	case awsStore:
		credentials := aws.Credentials{AccessKeyID: os.Getenv(s.AccessKeyEnv), SecretAccessKey: os.Getenv(s.SecretKeyEnv), SessionToken: auth}
		if !validValue(credentials.AccessKeyID) || !validValue(credentials.SecretAccessKey) {
			return nil, ErrInvalid
		}
		req.Header.Set("Content-Type", "application/x-amz-json-1.1")
		req.Header.Set("X-Amz-Target", op.target)
		digest := sha256.Sum256(raw)
		if v4.NewSigner().SignHTTP(ctx, credentials, req, hex.EncodeToString(digest[:]), "secretsmanager", s.Region, time.Now().UTC()) != nil {
			return nil, ErrInvalid
		}
	case vault:
		req.Header.Set("X-Vault-Token", auth)
	default:
		req.Header.Set("Authorization", "Bearer "+auth)
	}
	return req, nil
}

func (s store) exchange(ctx context.Context, token string) (string, error) {
	req, err := s.request(ctx, token)
	if err != nil {
		return "", ErrUnavailable
	}
	// Even a same-host redirect can change the secret path or operation.
	client := http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return "", ErrUnavailable
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", ErrUnavailable
	}
	const maxResponse = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	if err != nil || len(raw) > maxResponse {
		return "", ErrUnavailable
	}
	return s.decode(raw, token)
}

// Validate provider-specific acknowledgments. HTTP success alone can mean
// that a write is pending approval or that the secret value was withheld.
func (s store) decode(raw []byte, token string) (string, error) {
	switch s.Backend {
	case vault:
		var v struct {
			Data struct {
				Data     map[string]any
				Version  int
				Metadata struct {
					Destroyed    bool
					DeletionTime string `json:"deletion_time"`
				}
			}
		}
		if json.Unmarshal(raw, &v) != nil {
			break
		}
		if token != "" && v.Data.Version > 0 {
			return "", nil
		}
		if token == "" && !v.Data.Metadata.Destroyed && v.Data.Metadata.DeletionTime == "" {
			if value, ok := v.Data.Data[s.Field].(string); ok {
				return value, nil
			}
		}
	case infisical:
		var v struct {
			Secret struct {
				SecretKey, SecretValue string
				SecretValueHidden      bool
			}
		}
		if json.Unmarshal(raw, &v) != nil || v.Secret.SecretKey != s.Secret {
			break
		}
		if token != "" {
			return "", nil
		}
		if !v.Secret.SecretValueHidden {
			return v.Secret.SecretValue, nil
		}
	case awsStore:
		var v struct {
			VersionID, SecretString string
			VersionStages           []string
		}
		if json.Unmarshal(raw, &v) != nil || v.VersionID == "" {
			break
		}
		for _, stage := range v.VersionStages {
			if stage == "AWSCURRENT" {
				return v.SecretString, nil
			}
		}
	case google:
		var v struct {
			Name, State string
			Payload     struct {
				Data []byte
				CRC  *uint32 `json:"dataCrc32c,string"`
			}
		}
		if json.Unmarshal(raw, &v) != nil || v.Name == "" {
			break
		}
		if token != "" && v.State == "ENABLED" {
			return "", nil
		}
		if token == "" && v.Payload.CRC != nil && *v.Payload.CRC == crc32.Checksum(v.Payload.Data, castagnoli) {
			return string(v.Payload.Data), nil
		}
	case azure:
		var v struct {
			ID, Value  string
			Attributes struct {
				Enabled  bool
				Exp, Nbf int64
			}
		}
		now := time.Now().Unix()
		if json.Unmarshal(raw, &v) != nil || v.ID == "" || !v.Attributes.Enabled || v.Attributes.Nbf > now ||
			(v.Attributes.Exp != 0 && v.Attributes.Exp <= now) {
			break
		}
		if token == "" || v.Value == token {
			return v.Value, nil
		}
	}
	return "", ErrUnavailable
}
