// SPDX-License-Identifier: Apache-2.0

package delidevv1_test

import (
	"testing"

	delidevv1 "github.com/delinoio/mono/protos/delino/delidev/v1"
)

// The Rust client decodes these JSON keys in each WatchEvents frame.
func TestWatchEventsMessageKeys(t *testing.T) {
	t.Parallel()

	response := (&delidevv1.WatchEventsResponse{}).ProtoReflect().Descriptor()
	message := response.Oneofs().ByName("message")
	if message == nil {
		t.Fatal("WatchEventsResponse has no message oneof")
	}
	for _, key := range []string{"keepalive", "event", "checkRequest"} {
		if message.Fields().ByJSONName(key) == nil {
			t.Errorf("WatchEventsResponse.message has no JSON key %q", key)
		}
	}
}
