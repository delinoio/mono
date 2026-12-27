// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux

package dataplane

import (
	"bufio"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

// mdnsListenerCount returns the number of UDP sockets on the host that are
// bound to the multicast DNS port 5353. It reads the socket tables of the
// kernel, so it counts listeners of every process; the test compares two
// counts and so ignores a listener of another process that exists already.
func mdnsListenerCount(t *testing.T) int {
	t.Helper()
	const mdnsPortHex = ":14E9" // 5353
	count := 0
	for _, table := range []string{"/proc/net/udp", "/proc/net/udp6"} {
		f, err := os.Open(table)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			t.Fatalf("open %s: %v", table, err)
		}
		sc := bufio.NewScanner(f)
		sc.Scan() // header
		for sc.Scan() {
			fields := strings.Fields(sc.Text())
			if len(fields) > 1 && strings.HasSuffix(strings.ToUpper(fields[1]), mdnsPortHex) {
				count++
			}
		}
		if err := sc.Err(); err != nil {
			t.Fatalf("read %s: %v", table, err)
		}
		f.Close()
	}
	return count
}

// TestPeerConnectionOpensNoMulticastDNSListener checks that the production
// peer connection settings keep the ICE agent from binding the multicast DNS
// port while it gathers candidates. The agent contract allows only the
// ephemeral ICE UDP sockets of a session on the host network.
func TestPeerConnectionOpensNoMulticastDNSListener(t *testing.T) { //nolint:paralleltest // Not parallel: it compares host socket counts before and after, which other tests change.
	before := mdnsListenerCount(t)
	dp := New(Options{IncludeLoopback: true, InterfaceFilter: loopbackOnly})
	pc, err := dp.createPeerConnection(nil)
	if err != nil {
		t.Fatalf("create peer connection: %v", err)
	}
	defer pc.Close()
	if _, err := pc.CreateDataChannel(DataChannelLabel, nil); err != nil {
		t.Fatalf("create data channel: %v", err)
	}
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatalf("create offer: %v", err)
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		t.Fatalf("set local description: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	select {
	case <-gathered:
	case <-ctx.Done():
		t.Fatal("candidate gathering did not complete")
	}
	if !strings.Contains(pc.LocalDescription().SDP, "a=candidate") {
		t.Fatalf("no candidate gathered: %s", pc.LocalDescription().SDP)
	}
	if after := mdnsListenerCount(t); after != before {
		t.Fatalf("multicast DNS listeners on the host: before %d, after %d", before, after)
	}
}
