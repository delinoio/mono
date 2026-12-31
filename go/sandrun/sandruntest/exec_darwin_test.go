// SPDX-License-Identifier: Apache-2.0

package sandruntest

import "testing"

func TestExecChildStatusRequiresOriginalProcess(t *testing.T) {
	t.Parallel()
	const zombieState = 5
	tests := []struct {
		name                string
		startTime           int64
		currentSeconds      int64
		currentMicroseconds int64
		state               int8
		want                bool
	}{
		{name: "same child running", startTime: 1_000_002, currentSeconds: 1, currentMicroseconds: 2, state: 2},
		{name: "same child exited", startTime: 1_000_002, currentSeconds: 1, currentMicroseconds: 2, state: zombieState, want: true},
		{name: "reused pid belongs to another zombie", startTime: 1_000_002, currentSeconds: 1, currentMicroseconds: 3, state: zombieState},
		{name: "reused pid belongs to another running process", startTime: 1_000_002, currentSeconds: 1, currentMicroseconds: 3, state: 2},
		{name: "missing original identity", currentSeconds: 1, currentMicroseconds: 2, state: zombieState},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := execChildStatusIsExited(test.startTime, test.currentSeconds, test.currentMicroseconds, test.state, zombieState); got != test.want {
				t.Errorf("execChildStatusIsExited() = %t, want %t", got, test.want)
			}
		})
	}
}
