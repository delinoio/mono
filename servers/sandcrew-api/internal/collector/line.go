// SPDX-License-Identifier: FSL-1.1-ALv2

// Package collector reads the events of the bridge from its stdout and from
// the guest event log and applies them to the session.
package collector

import (
	"bytes"
	"errors"
	"math"

	"google.golang.org/protobuf/encoding/protojson"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/metrics"
)

// MaxLine is the largest line, including its newline.
const MaxLine = 4 << 20

// line is one complete line. Data is nil when the line is over the limit.
type line struct {
	start, size int64
	data        []byte
}

func (l line) end() int64 { return l.start + l.size }

// splitter cuts a byte stream into lines with a bounded buffer: it keeps at
// most MaxLine bytes of a line and only counts the rest.
type splitter struct {
	buf   []byte
	size  int64 // of the current line, also of the bytes that buf lacks
	start int64
	// skip drops the bytes until the first newline, because the stream started
	// inside a line that the reader cannot see from its start.
	skip bool
}

func (s *splitter) reset(offset int64, partial bool) {
	*s = splitter{start: offset, skip: partial}
}

// next is the offset of the next byte that the splitter needs.
func (s *splitter) next() int64 { return s.start + s.size }

// write adds bytes and passes each complete line to emit. The data of a line
// is valid only during the call.
func (s *splitter) write(data []byte, emit func(line) error) error {
	for len(data) > 0 {
		i := bytes.IndexByte(data, '\n')
		part := data
		if i >= 0 {
			part = data[:i+1]
		}
		data = data[len(part):]
		s.size += int64(len(part))
		if !s.skip && s.size <= MaxLine {
			s.buf = append(s.buf, part...)
		}
		if i < 0 {
			continue
		}
		l := line{start: s.start, size: s.size}
		if s.size <= MaxLine {
			l.data = s.buf
		}
		skipped := s.skip
		s.start, s.size, s.skip = l.end(), 0, false
		if !skipped {
			if err := emit(l); err != nil {
				return err
			}
		}
		if cap(s.buf) > 1<<20 {
			s.buf = nil
		}
		s.buf = s.buf[:0]
	}
	return nil
}

// parsed is a classified line.
type parsed struct {
	start, end int64
	event      *pb.BridgeEvent
	encoded    []byte // the stored form
	bad        bool
	reason     metrics.LineReason
}

// stdoutOnly reports an event that repeats the last logged position. It never
// takes part in the sequence check.
func (p *parsed) stdoutOnly() bool {
	return p.event.GetCredentialUpdate() != nil || p.event.GetBridgeError().GetKind() == pb.BridgeErrorKind_BRIDGE_ERROR_KIND_EVENT_LOG_WRITE_FAILED
}

var decoder = protojson.UnmarshalOptions{DiscardUnknown: true}

func parse(l line) *parsed {
	p := &parsed{start: l.start, end: l.end()}
	if l.data == nil {
		p.bad, p.reason = true, metrics.LineTooLong
		return p
	}
	p.event = new(pb.BridgeEvent)
	// protojson accepts no trailing data, and it rejects a line that is not an
	// object. A position over the range of the database is not a position.
	if decoder.Unmarshal(bytes.TrimSuffix(l.data, []byte{'\n'}), p.event) != nil ||
		p.event.Sequence > math.MaxInt64 || p.event.LogEndOffset > math.MaxInt64 {
		p.bad, p.reason = true, metrics.Unparsable
		p.event = nil
		return p
	}
	if p.stdoutOnly() {
		// The diagnostic uses only the kind and envelope positions.
		if bridgeErr := p.event.GetBridgeError(); bridgeErr != nil {
			bridgeErr.Message = ""
		}
		return p
	}
	var err error
	if p.encoded, err = encode(p.event); err != nil {
		p.bad, p.reason = true, metrics.Unparsable
		p.event = nil
		if errors.Is(err, errLong) {
			p.reason = metrics.LineTooLong
		}
	}
	return p
}
