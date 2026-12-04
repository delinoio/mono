// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/pion/webrtc/v4"
)

func TestP2PTextMessageEndsSession(t *testing.T) {
	t.Parallel()

	validFrame := datapath.MustNewFrame(1, "", &ownsandv1.ErrorDetail{Message: "x"})
	frameBytes, err := datapath.AppendFrame(nil, validFrame)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		data []byte
	}{
		{name: "empty text", data: nil},
		{name: "text with frame bytes", data: frameBytes},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, st1, st2 := newDispatchSession(t)
			// The decoder stays unset: a text message must not reach it.

			queued := datapath.MustNewFrame(1, "", &ownsandv1.ErrorDetail{Message: "queued"})
			s.dispatch(queued)
			s.onMessage(webrtc.DataChannelMessage{IsString: true, Data: tc.data})

			if !s.isDone() {
				t.Fatal("a text message did not end the session")
			}
			var failed *errP2PFailed
			if !errors.As(s.endErr, &failed) {
				t.Fatalf("end error = %v, want errP2PFailed", s.endErr)
			}
			if !errors.Is(s.endErr, errP2PTextMessage) {
				t.Fatalf("end error = %v, want the fixed text message diagnostic", s.endErr)
			}

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			// The frame queued before the text message is still delivered.
			got, err := st1.recvNext(ctx, nil)
			if err != nil || got != queued {
				t.Fatalf("stream 1 first receive = %v, %v, want the queued frame", got, err)
			}
			for i, st := range []*p2pStream{st1, st2} {
				if _, err := st.recvNext(ctx, nil); !errors.As(err, &failed) {
					t.Fatalf("stream %d error = %v, want errP2PFailed", i+1, err)
				}
			}
		})
	}
}

func TestP2PBinaryMessageStillReachesStream(t *testing.T) {
	t.Parallel()
	s, st1, _ := newDispatchSession(t)
	s.dec = datapath.NewDecoder()

	f := datapath.MustNewFrame(1, "", &ownsandv1.ErrorDetail{Message: "x"})
	b, err := datapath.AppendFrame(nil, f)
	if err != nil {
		t.Fatal(err)
	}
	s.onMessage(webrtc.DataChannelMessage{Data: b})
	if s.isDone() {
		t.Fatal("a binary message ended the session")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got, err := st1.recvNext(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.GetStreamId() != 1 || got.GetError().GetMessage() != "x" {
		t.Fatalf("stream 1 received %v", got)
	}
}
