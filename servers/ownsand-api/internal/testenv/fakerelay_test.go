// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import (
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// The backpressure fixtures depend on the receive boundary of a paused relay,
// so a pause that follows a resume before the read loop runs must keep the
// loop from starting a receive or recording a frame.
func TestFakeRelayPauseAfterRapidResume(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &FakeRelay{changed: make(chan struct{}), closed: make(chan struct{}), streams: map[uint64]*RelayStream{}, received: map[uint64]bool{}}
		var receives atomic.Int32
		responses := make(chan *ownsandv1.ConnectResponse)
		r.PauseReads()
		go r.read(func() (*ownsandv1.ConnectResponse, error) {
			receives.Add(1)
			resp, ok := <-responses
			if !ok {
				return nil, errors.New("closed")
			}
			return resp, nil
		})
		synctest.Wait()

		// ResumeReads and PauseReads under one hold of the mutex, so the woken
		// read loop always runs after the second pause.
		resumeAndPause := func() {
			r.mu.Lock()
			close(r.paused)
			r.paused = make(chan struct{})
			r.mu.Unlock()
			synctest.Wait()
		}
		resumeAndPause()
		if n := receives.Load(); n != 0 {
			t.Errorf("receives started while paused = %d, want 0", n)
		}
		r.ResumeReads()
		synctest.Wait()
		if n := receives.Load(); n != 1 {
			t.Errorf("receives after resume = %d, want 1", n)
		}

		// The frame of a receive that is in progress stays unrecorded.
		r.PauseReads()
		responses <- &ownsandv1.ConnectResponse{Frame: datapath.MustNewFrame(1, "sandbox", &ownsandv1.RelayStreamOpen{})}
		synctest.Wait()
		resumeAndPause()
		if n := len(r.Frames()); n != 0 {
			t.Errorf("frames recorded while paused = %d, want 0", n)
		}
		r.ResumeReads()
		synctest.Wait()
		if n := len(r.Frames()); n != 1 {
			t.Errorf("frames after resume = %d, want 1", n)
		}
		close(responses)
		synctest.Wait()
	})
}
