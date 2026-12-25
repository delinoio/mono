// SPDX-License-Identifier: FSL-1.1-ALv2

package server

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	rpc "github.com/delinoio/mono/protos/delino/sandcrew/v1/sandcrewv1connect"
)

func TestListeners(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	listen := func() net.Listener {
		t.Helper()
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
		return l
	}
	pub, priv := listen(), listen()
	done := make(chan error, 1)
	metrics := http.NewServeMux()
	metrics.HandleFunc("GET /metrics", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "metric") })
	go func() { done <- serve(ctx, pub, priv, NewHandler(nil, nil), metrics) }()
	for _, h2 := range []bool{false, true} {
		var p http.Protocols
		p.SetHTTP1(!h2)
		p.SetUnencryptedHTTP2(h2)
		client := http.Client{Transport: &http.Transport{Protocols: &p}, Timeout: 3 * time.Second}
		for _, tc := range []struct {
			l          net.Listener
			path, body string
			code       int
		}{
			{pub, "/healthz", "ok", 200}, {pub, "/metrics", "", 404}, {priv, "/metrics", "metric", 200}, {priv, "/healthz", "", 404},
		} {
			res, err := client.Get("http://" + tc.l.Addr().String() + tc.path)
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(res.Body)
			res.Body.Close()
			if err != nil || res.StatusCode != tc.code || (res.ProtoMajor == 2) != h2 || !strings.Contains(string(data), tc.body) {
				t.Fatal(tc.path, res.StatusCode, res.Proto, err)
			}
		}
		client.CloseIdleConnections()
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestCORS(t *testing.T) {
	h := NewHandler([]string{"https://console.test"}, nil)
	for _, origin := range []string{"https://console.test", "https://other.test"} {
		r := httptest.NewRequest("OPTIONS", "/rpc", nil)
		r.Header.Set("Origin", origin)
		r.Header.Set("Access-Control-Request-Method", "POST")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if origin == "https://console.test" {
			if w.Code != 204 || w.Header().Get("Access-Control-Allow-Origin") != origin || !strings.Contains(w.Header().Get("Access-Control-Allow-Headers"), "Authorization") {
				t.Fatal(w.Code, w.Header())
			}
		} else if w.Code != 403 || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatal("accepted foreign origin")
		}
	}
}

func TestLimits(t *testing.T) {
	now := time.Now()
	l := NewLimits(func() time.Time { return now })
	check := func(err error, ok bool) {
		t.Helper()
		if ok && err != nil || !ok && connect.CodeOf(err) != connect.CodeResourceExhausted {
			t.Fatal(ok, err)
		}
	}
	ip := netip.MustParseAddr("127.0.0.1")
	for i := range 61 {
		check(l.Address(ip), i < 60)
		check(l.RPC(rpc.SessionServiceSendMessageProcedure, "u", "org"), i < 60)
		check(l.RPC(rpc.SessionServiceCreateSessionProcedure, fmt.Sprint(i), "org"), i < 60)
	}
	check(l.RPC(rpc.SessionServiceCancelTurnProcedure, "u", "other"), false)
	for i := range 11 {
		check(l.RPC(rpc.SessionServiceRestartSessionFromTranscriptProcedure, "60", "other"), i < 10)
	}
	now = now.Add(time.Second / 2)
	check(l.Address(ip), true)
	check(l.Address(ip), false)
	now = now.Add(6 * time.Second)
	check(l.RPC(rpc.SessionServiceCreateSessionProcedure, "60", "other"), true)
}
