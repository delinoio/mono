// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package dataplane

import (
	"slices"
	"testing"
	"time"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

const textTestStreamID uint64 = 3

// textTestRequest returns the data channel message of one valid exec request.
func textTestRequest(t *testing.T, w *world) []byte {
	t.Helper()
	msgs, err := datapath.EncodeMessages(datapath.MustNewFrame(textTestStreamID, w.sandbox, w.execReq("/bin/sh", "-c", ":")))
	if err != nil || len(msgs) != 1 {
		t.Fatalf("encode request: %d messages, %v", len(msgs), err)
	}
	return msgs[0]
}

// The data channel carries binary messages only: a text message ends the
// session as a peer failure, whether it is empty or holds a valid request
// frame, before the agent decodes it or refreshes the activity timestamp.
func TestSessionEndsOnTextMessage(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{name: "empty", data: []byte{}},
		{name: "valid request frame", data: textTestRequest(t, w)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dp, dispatcher, c, s := limitedSession(t, w, SessionLimits{}, Timing{SessionIdle: time.Hour})
			activity := time.Now().Add(-30 * time.Minute)
			s.setActivity(activity)

			if err := c.dc.SendText(string(tc.data)); err != nil {
				t.Fatal(err)
			}

			waitFor(t, "the session to end", func() bool {
				dp.mu.Lock()
				defer dp.mu.Unlock()
				return dp.sessions[s.id] == nil
			})
			c.waitClosed()
			if ended, reason := s.endState(); !ended || reason != ownsandv1.SessionEndReason_SESSION_END_REASON_UNSPECIFIED {
				t.Fatalf("ended %v reason %v, want a peer failure", ended, reason)
			}
			s.mu.Lock()
			got := s.activity
			s.mu.Unlock()
			if !got.Equal(activity) {
				t.Errorf("activity refreshed by %v", got.Sub(activity))
			}
			if open := s.openStreams(); open != 0 {
				t.Errorf("%d streams registered", open)
			}
			if started := dispatcher.startedStreams(); len(started) != 0 {
				t.Errorf("dispatcher started streams %v", started)
			}
			if len(c.frames) != 0 {
				t.Errorf("%d frames sent to the caller", len(c.frames))
			}
		})
	}
}

// The control case of TestSessionEndsOnTextMessage: the same bytes as binary
// messages, also after an empty one, are served and keep the session open.
func TestSessionServesBinaryMessage(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	_, dispatcher, c, s := limitedSession(t, w, SessionLimits{}, Timing{SessionIdle: time.Hour})
	activity := time.Now().Add(-30 * time.Minute)
	s.setActivity(activity)

	for _, data := range [][]byte{{}, textTestRequest(t, w)} {
		if err := c.dc.Send(data); err != nil {
			t.Fatal(err)
		}
	}

	waitFor(t, "the request to reach the dispatcher", func() bool {
		return slices.Equal(dispatcher.startedStreams(), []uint64{textTestStreamID})
	})
	if ended, reason := s.endState(); ended {
		t.Fatalf("session ended with %v", reason)
	}
	s.mu.Lock()
	got := s.activity
	s.mu.Unlock()
	if !got.After(activity) {
		t.Error("a binary message did not refresh the activity")
	}
}
