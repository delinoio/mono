// SPDX-License-Identifier: Apache-2.0

// Package pushfixture runs local servers that behave like Apple Push
// Notification service and Firebase Cloud Messaging. Tests use them, so that no
// test calls a real service.
package pushfixture

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/go-jose/go-jose/v4"
)

// The identifiers that the fixtures accept.
const (
	KeyID     = "ABC123DEFG"
	TeamID    = "DEF123GHIJ"
	Topic     = "io.example.app"
	ProjectID = "example-project"
	Email     = "relay@example-project.iam.gserviceaccount.com"
)

// Request is a push that a fixture received.
type Request struct {
	Token  string
	Header http.Header
	Body   []byte
	// IssuedAt is the time of the APNs provider token.
	IssuedAt int64
}

// Response is the answer to a push. The zero value accepts it.
type Response struct {
	Status int
	Header map[string]string
	Body   string
}

// Server is a fixture of one platform.
type Server struct {
	URL       string
	Transport http.RoundTripper
	// Key is the .p8 file of the APNs fixture or the service account of the FCM
	// fixture.
	Key []byte
	// Requests receives every push.
	Requests chan Request

	mu        sync.Mutex
	responses []Response
	logins    int
}

// Respond queues the answers to the next pushes. The fixture accepts the pushes
// after them.
func (s *Server) Respond(responses ...Response) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.responses = append(s.responses, responses...)
}

// Logins returns how many access tokens the FCM fixture gave out.
func (s *Server) Logins() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.logins
}

func (s *Server) answer(w http.ResponseWriter, r Request) {
	s.mu.Lock()
	response := Response{}
	if len(s.responses) > 0 {
		response, s.responses = s.responses[0], s.responses[1:]
	}
	s.mu.Unlock()
	s.Requests <- r
	for name, value := range response.Header {
		w.Header().Set(name, value)
	}
	if response.Status != 0 {
		w.WriteHeader(response.Status)
	}
	_, _ = io.WriteString(w, response.Body)
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func pkcs8(t testing.TB, key any) []byte {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	must(t, err)
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
}

// verify returns the claims of a signed token.
func verify(token string, algorithm jose.SignatureAlgorithm, key any, keyID string) (claims map[string]any, ok bool) {
	signed, err := jose.ParseSigned(token, []jose.SignatureAlgorithm{algorithm})
	if err != nil || signed.Signatures[0].Protected.KeyID != keyID {
		return nil, false
	}
	payload, err := signed.Verify(key)
	if err != nil {
		return nil, false
	}
	return claims, json.Unmarshal(payload, &claims) == nil
}

// NewAPNs starts an APNs fixture. It accepts only HTTP/2 and valid provider
// tokens.
func NewAPNs(t testing.TB) *Server {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(t, err)
	s := &Server{Key: pkcs8(t, key), Requests: make(chan Request, 1000)}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		device, found := strings.CutPrefix(r.URL.Path, "/3/device/")
		if r.ProtoMajor != 2 || r.Method != http.MethodPost || !found {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"reason":"BadPath"}`)
			return
		}
		claims, ok := verify(strings.TrimPrefix(r.Header.Get("Authorization"), "bearer "), jose.ES256, &key.PublicKey, KeyID)
		issuedAt, _ := claims["iat"].(float64)
		if !ok || claims["iss"] != TeamID {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"reason":"InvalidProviderToken"}`)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if len(body) > 4096 {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			_, _ = io.WriteString(w, `{"reason":"PayloadTooLarge"}`)
			return
		}
		s.answer(w, Request{Token: device, Header: r.Header, Body: body, IssuedAt: int64(issuedAt)})
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)
	s.URL, s.Transport = server.URL, server.Client().Transport
	return s
}

// NewFCM starts an FCM fixture with a token server.
func NewFCM(t testing.TB) *Server {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	must(t, err)
	s := &Server{Requests: make(chan Request, 1000)}
	const access = "fixture-access-token"
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		claims, ok := verify(r.FormValue("assertion"), jose.RS256, &key.PublicKey, "fixture-key")
		if !ok || r.FormValue("grant_type") != "urn:ietf:params:oauth:grant-type:jwt-bearer" || claims["iss"] != Email ||
			claims["scope"] != "https://www.googleapis.com/auth/firebase.messaging" || claims["aud"] != server.URL+"/token" {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		s.logins++
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"`+access+`","token_type":"Bearer","expires_in":3600}`)
	})
	mux.HandleFunc("POST /v1/projects/"+ProjectID+"/messages:send", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+access {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"status":"UNAUTHENTICATED"}}`)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var message struct {
			Message struct {
				Token string `json:"token"`
			} `json:"message"`
		}
		_ = json.Unmarshal(body, &message)
		s.answer(w, Request{Token: message.Message.Token, Header: r.Header, Body: body})
	})
	s.URL = server.URL
	s.Key, err = json.Marshal(map[string]string{
		"type": "service_account", "project_id": ProjectID, "private_key_id": "fixture-key", "private_key": string(pkcs8(t, key)),
		"client_email": Email, "token_uri": server.URL + "/token",
	})
	must(t, err)
	return s
}
