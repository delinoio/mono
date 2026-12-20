// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"fmt"
	"strings"
)

// parseProcStatState returns the process state letter from the contents of a
// Linux /proc/<pid>/stat file. The command name is the second field, sits in
// parentheses and may itself contain spaces and parentheses, so the state is
// the first field after the last closing parenthesis. A malformed line is an
// error and never a state, so an unknown state cannot pass as an exit.
func parseProcStatState(stat string) (byte, error) {
	end := strings.LastIndexByte(stat, ')')
	if end < 0 {
		return 0, fmt.Errorf("process stat %q has no command name terminator", stat)
	}
	fields := strings.Fields(stat[end+1:])
	if len(fields) == 0 || len(fields[0]) != 1 {
		return 0, fmt.Errorf("process stat %q has no single-letter state", stat)
	}
	return fields[0][0], nil
}

// procStateExited reports whether a process state letter means the process
// has terminated and only awaits collection by its reaper: Z is a zombie and
// X is dead. Every other state, including unknown letters, is not an exit.
func procStateExited(state byte) bool {
	return state == 'Z' || state == 'X'
}
