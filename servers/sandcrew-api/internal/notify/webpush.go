// SPDX-License-Identifier: FSL-1.1-ALv2

// Package notify sends encrypted Web Push notifications for session owners.
package notify

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/delinoio/mono/servers/internal/weborigin"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/config"
)

var encoding = base64.RawURLEncoding

// Keys is the encrypted subscription record's plaintext representation.
type Keys struct {
	P256DH string `json:"p256dh"`
	Auth   string `json:"auth"`
}

var errKeys = errors.New("invalid subscription keys")

// RFC 8291 section 3.4. The receiver public key precedes the ephemeral
// sender public key in the key derivation context.
func derive(shared, auth, salt, receiver, sender []byte) (cipher.AEAD, []byte, error) {
	info := "WebPush: info\x00" + string(receiver) + string(sender)
	ikm, err := hkdf.Key(sha256.New, shared, auth, info, 32)
	if err != nil {
		return nil, nil, err
	}
	key, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, nil, err
	}
	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}
	gcm, err := cipher.NewGCM(block)
	return gcm, nonce, err
}

func encrypt(keys Keys, payload []byte) ([]byte, error) {
	// One 4096-byte push body, including the 86-byte header, delimiter and tag.
	if len(payload) > 3993 {
		return nil, errors.New("push payload too large")
	}
	auth, err := encoding.DecodeString(keys.Auth)
	if err != nil || len(auth) != 16 {
		return nil, errKeys
	}
	receiver, err := encoding.DecodeString(keys.P256DH)
	if err != nil {
		return nil, errKeys
	}
	peer, err := ecdh.P256().NewPublicKey(receiver)
	if err != nil {
		return nil, errKeys
	}
	ephemeral, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	shared, err := ephemeral.ECDH(peer)
	if err != nil {
		return nil, err
	}
	sender := ephemeral.PublicKey().Bytes()
	salt := make([]byte, 16)
	if _, err = rand.Read(salt); err != nil {
		return nil, err
	}
	gcm, nonce, err := derive(shared, auth, salt, receiver, sender)
	if err != nil {
		return nil, err
	}
	header := binary.BigEndian.AppendUint32(salt, 4096)
	header = append(header, byte(len(sender)))
	header = append(header, sender...)
	return gcm.Seal(header, nonce, append(bytes.Clone(payload), 2), nil), nil
}

func authorization(v *config.VAPID, audience string) (string, error) {
	claims, err := json.Marshal(map[string]any{"aud": audience, "sub": v.Subject, "exp": time.Now().Add(12 * time.Hour).Unix()})
	if err != nil {
		return "", err
	}
	text := encoding.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`)) + "." + encoding.EncodeToString(claims)
	hash := sha256.Sum256([]byte(text))
	r, s, err := ecdsa.Sign(rand.Reader, v.PrivateKey, hash[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return "vapid t=" + text + "." + encoding.EncodeToString(sig) + ", k=" + v.PublicKey, nil
}

// Subscription URLs come from browsers. Check the actual dial address after
// DNS resolution and never forward the signed request through a redirect.
func pushClient() *http.Client {
	dialer := net.Dialer{Control: func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		ip := ap.Addr().Unmap()
		if err != nil || !ip.IsGlobalUnicast() || ip.IsPrivate() || netip.MustParsePrefix("100.64.0.0/10").Contains(ip) {
			return errors.New("invalid push destination")
		}
		return nil
	}}
	return &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DialContext: dialer.DialContext, IdleConnTimeout: time.Minute}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
func (s *Sender) post(ctx context.Context, endpoint string, keys Keys, payload []byte) (int, deliveryErrorKind) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.User != nil || strings.Contains(endpoint, "#") {
		return 0, deliveryRequest
	}
	origin, ok := weborigin.Canonical(u)
	if !ok {
		return 0, deliveryRequest
	}
	header, err := authorization(s.vapid, origin)
	if err != nil {
		return 0, deliveryRequest
	}
	body, err := encrypt(keys, payload)
	if errors.Is(err, errKeys) {
		return 0, deliveryKeys
	}
	if err != nil {
		return 0, deliveryRequest
	}
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, deliveryRequest
	}
	req.Header.Set("Authorization", header)
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", "86400")
	res, err := s.client.Do(req)
	if err != nil {
		return 0, deliveryTransport
	}
	defer res.Body.Close()
	return res.StatusCode, ""
}
