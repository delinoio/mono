// SPDX-License-Identifier: FSL-1.1-ALv2

package guestsync

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// fakeGuest returns an early status or answers each exec with a fixed exit event.
type fakeGuest struct {
	ownsandv1connect.UnimplementedGuestServiceHandler
	exited *ownsandv1.ExecExited
	err    error
	// commands receives the command of each exec when it is not nil.
	commands chan<- []string
}

func (g *fakeGuest) Serve(_ context.Context, s *connect.BidiStream[ownsandv1.ServeRequest, ownsandv1.ServeResponse]) error {
	if g.exited == nil {
		return g.err
	}
	for {
		req, err := s.Receive()
		if err != nil {
			return nil
		}
		exec := req.GetFrame().GetExecRequest()
		if exec == nil {
			continue
		}
		if g.commands != nil {
			g.commands <- exec.GetCommand()
		}
		if err := s.Send(&ownsandv1.ServeResponse{Frame: datapath.MustNewFrame(req.GetFrame().GetStreamId(), exec.GetSandboxId(),
			&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: g.exited}})}); err != nil {
			return nil
		}
	}
}

func TestSyncExitStatus(t *testing.T) {
	cases := []struct {
		name    string
		exited  *ownsandv1.ExecExited
		wantErr string
	}{
		{"zero exit", &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0}}, ""},
		{"nonzero exit", &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 3}}, "exited with 3"},
		{"signal", &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_Signal{Signal: 9}}, "signal 9"},
		{"missing status", &ownsandv1.ExecExited{}, "without a status"},
		{"timed out", &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0}, TimedOut: true}, "timed out"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dial := startGuest(t, &fakeGuest{exited: tc.exited})
			err := Sync(context.Background(), "sandbox", dial)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("Sync() = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Sync() = %v, want error containing %q", err, tc.wantErr)
			}
		})
	}
}

// Freeze and Thaw run the fsfreeze command of the guest on the root file
// system and fail on every exit that is not a normal zero exit.
func TestFreezeAndThawCommandAndExitStatus(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		run     func(context.Context, string, guestclient.Dialer) error
		want    []string
		failure string
	}{
		{"freeze", Freeze, []string{"fsfreeze", "--freeze", "/"}, "fsfreeze exited with 1"},
		{"thaw", Thaw, []string{"fsfreeze", "--unfreeze", "/"}, "fsfreeze exited with 1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			commands := make(chan []string, 1)
			dial := startGuest(t, &fakeGuest{
				exited:   &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0}},
				commands: commands,
			})
			if err := tc.run(context.Background(), "sandbox", dial); err != nil {
				t.Fatalf("%s = %v, want nil", tc.name, err)
			}
			if got := <-commands; strings.Join(got, " ") != strings.Join(tc.want, " ") {
				t.Fatalf("%s ran %q, want %q", tc.name, got, tc.want)
			}

			for name, exited := range map[string]*ownsandv1.ExecExited{
				"nonzero exit":   {Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 1}},
				"signal":         {Status: &ownsandv1.ExecExited_Signal{Signal: 9}},
				"missing status": {},
			} {
				dial := startGuest(t, &fakeGuest{exited: exited})
				if err := tc.run(context.Background(), "sandbox", dial); err == nil {
					t.Errorf("%s with %s = nil, want an error", tc.name, name)
				}
			}
			dial = startGuest(t, &fakeGuest{exited: &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 1}}})
			if err := tc.run(context.Background(), "sandbox", dial); err == nil || !strings.Contains(err.Error(), tc.failure) {
				t.Errorf("%s = %v, want error containing %q", tc.name, err, tc.failure)
			}
		})
	}
}

func TestRunDialFailure(t *testing.T) {
	t.Parallel()

	cause := errors.New("guest dial failed")
	dial := func(context.Context) (net.Conn, error) { return nil, cause }
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, err := Run(ctx, "sandbox", dial, []string{"sync"})
	var dialErr *guestclient.DialError
	if !errors.As(err, &dialErr) || !errors.Is(err, cause) {
		t.Fatalf("Run() error = %v, want a DialError that wraps %v", err, cause)
	}
}

func TestRunEarlyGuestStatus(t *testing.T) {
	t.Parallel()

	t.Run("RPC error", func(t *testing.T) {
		t.Parallel()

		const message = "guest command denied"
		dial := startGuest(t, &fakeGuest{err: connect.NewError(connect.CodePermissionDenied, errors.New(message))})
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		_, err := Run(ctx, "sandbox", dial, []string{"sync"})
		var status *connect.Error
		if !errors.As(err, &status) || status.Code() != connect.CodePermissionDenied || status.Message() != message {
			t.Fatalf("Run() error = %v, want permission_denied with message %q", err, message)
		}
	})
	t.Run("empty response", func(t *testing.T) {
		t.Parallel()

		dial := startGuest(t, &fakeGuest{})
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if _, err := Run(ctx, "sandbox", dial, []string{"sync"}); !errors.Is(err, io.EOF) {
			t.Fatalf("Run() error = %v, want EOF", err)
		}
	})
}

func startGuest(t *testing.T, guest ownsandv1connect.GuestServiceHandler) guestclient.Dialer {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle(ownsandv1connect.NewGuestServiceHandler(guest))
	var protocols http.Protocols
	protocols.SetUnencryptedHTTP2(true)
	srv := httptest.NewUnstartedServer(mux)
	srv.Config.Protocols = &protocols
	srv.Start()
	t.Cleanup(srv.Close)
	return func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", srv.Listener.Addr().String())
	}
}
