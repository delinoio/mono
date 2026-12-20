// SPDX-License-Identifier: FSL-1.1-ALv2

package dbtest

import (
	"encoding/binary"
	"io"
)

// startupProtocolVersion is the protocol version 3.0 code that a PostgreSQL
// StartupMessage carries after its length.
const startupProtocolVersion = 196608

// ReadStartup reads the 8-byte header of the first message on a client
// connection and reports whether it is a PostgreSQL protocol 3.0 startup
// message. A loopback fixture that stalls the handshake uses it to prove that
// the client reached the server and sent its startup message before the
// fixture withheld its reply. A client that fails before it dials, for example
// on a configuration error, never sends one. Fixture URLs must use
// sslmode=disable, because a TLS-capable client sends an SSL request first.
func ReadStartup(r io.Reader) bool {
	var header [8]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return false
	}
	length := binary.BigEndian.Uint32(header[:4])
	return length >= uint32(len(header)) && binary.BigEndian.Uint32(header[4:]) == startupProtocolVersion
}
