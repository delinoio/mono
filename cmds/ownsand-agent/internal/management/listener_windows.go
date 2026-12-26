// SPDX-License-Identifier: FSL-1.1-ALv2

package management

import (
	"errors"
	"io"
	"net"
	"os"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// Claim keeps a first-instance handle across boot, enrollment and shutdown.
// The listener accepts no clients, and the OS releases it on a crash.
func Claim() (io.Closer, error) {
	return winio.ListenPipe(`\\.\pipe\ownsand-agent-instance`, &winio.PipeConfig{SecurityDescriptor: "D:P(A;;GA;;;SY)(A;;GA;;;BA)"})
}

func pipeSecurity(owner string) (string, error) {
	sid, err := windows.StringToSid(owner)
	if err != nil || sid.String() != owner {
		return "", errors.New("invalid desktop owner SID")
	}
	// FILE_GENERIC_WRITE also grants FILE_CREATE_PIPE_INSTANCE. Grant
	// individual client rights instead so only SYSTEM can add instances.
	return "O:SYD:P(A;;GA;;;SY)(A;;0x0012019b;;;" + sid.String() + ")", nil
}

func listen(owner string, _ os.FileInfo) (net.Listener, error) {
	sd, err := pipeSecurity(owner)
	if err != nil {
		return nil, err
	}
	return winio.ListenPipe(`\\.\pipe\ownsand-agent`, &winio.PipeConfig{SecurityDescriptor: sd, InputBufferSize: 8192, OutputBufferSize: 8192})
}

// The kernel checks each connection against the protected pipe DACL.
// go-winio creates the pipe with FILE_PIPE_REJECT_REMOTE_CLIENTS.
func authorized(net.Conn, string) bool { return true }
