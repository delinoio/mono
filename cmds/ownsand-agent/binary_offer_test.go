// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package main

import (
	"errors"
	"fmt"
	"time"

	"github.com/pion/webrtc/v4"
)

// errGatheringTimeout reports that ICE gathering did not complete in time.
var errGatheringTimeout = errors.New("ICE gathering did not complete before the deadline")

// offerPeer is the part of a peer connection that createLocalOffer uses. The
// seam lets a unit test drive the failure and timeout paths, which a real
// WebRTC peer connection does not produce on demand.
type offerPeer interface {
	CreateOffer(*webrtc.OfferOptions) (webrtc.SessionDescription, error)
	SetLocalDescription(webrtc.SessionDescription) error
	// GatheringComplete returns a channel that closes when ICE gathering
	// ends. It must be called before SetLocalDescription starts gathering.
	GatheringComplete() <-chan struct{}
	LocalDescription() *webrtc.SessionDescription
}

// pionOfferPeer adapts a pion peer connection to offerPeer.
type pionOfferPeer struct{ *webrtc.PeerConnection }

func (p pionOfferPeer) GatheringComplete() <-chan struct{} {
	return webrtc.GatheringCompletePromise(p.PeerConnection)
}

// createLocalOffer creates an offer, sets it as the local description and
// waits for ICE gathering, so that the returned SDP carries every candidate.
// A CreateOffer or SetLocalDescription error returns at once, before any wait
// for gathering; the wait ends with errGatheringTimeout after gatherTimeout.
func createLocalOffer(peer offerPeer, gatherTimeout time.Duration) (string, error) {
	offer, err := peer.CreateOffer(nil)
	if err != nil {
		return "", fmt.Errorf("create offer: %w", err)
	}
	gathered := peer.GatheringComplete()
	if err := peer.SetLocalDescription(offer); err != nil {
		return "", fmt.Errorf("set local description: %w", err)
	}
	timer := time.NewTimer(gatherTimeout)
	defer timer.Stop()
	select {
	case <-gathered:
	case <-timer.C:
		return "", fmt.Errorf("wait for ICE gathering: %w", errGatheringTimeout)
	}
	local := peer.LocalDescription()
	if local == nil {
		return "", errors.New("local description is empty after ICE gathering")
	}
	return local.SDP, nil
}
