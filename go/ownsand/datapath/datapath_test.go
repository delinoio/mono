// SPDX-License-Identifier: Apache-2.0

package datapath

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

const sandboxID = "0192f4b6-7c3a-7def-8abc-0123456789ab"

// samplePayload pairs a payload with the DataFrameKind it must map to. The
// expected kinds are written out by hand, independently of PayloadKind, so a
// swapped mapping fails the fixture instead of passing as a permutation.
type samplePayload struct {
	payload proto.Message
	want    ownsandv1.DataFrameKind
}

// sampleFrames returns one payload of every kind with its expected kind.
func sampleFrames() []samplePayload {
	return []samplePayload{
		{&ownsandv1.RelayStreamOpen{GrantId: sandboxID, InitialWindowBytes: MinWindowSize}, ownsandv1.DataFrameKind_DATA_FRAME_KIND_RELAY_STREAM_OPEN},
		{&ownsandv1.RelayStreamClose{}, ownsandv1.DataFrameKind_DATA_FRAME_KIND_RELAY_STREAM_CLOSE},
		{&ownsandv1.RelayWindowUpdate{IncrementBytes: 1024}, ownsandv1.DataFrameKind_DATA_FRAME_KIND_RELAY_WINDOW_UPDATE},
		{&ownsandv1.RelayKeepalive{EchoRequested: true}, ownsandv1.DataFrameKind_DATA_FRAME_KIND_RELAY_KEEPALIVE},
		{&ownsandv1.SupportedFrameKinds{Kinds: AllKinds()}, ownsandv1.DataFrameKind_DATA_FRAME_KIND_SUPPORTED_FRAME_KINDS},
		{&ownsandv1.SessionEnd{Reason: ownsandv1.SessionEndReason_SESSION_END_REASON_IDLE}, ownsandv1.DataFrameKind_DATA_FRAME_KIND_SESSION_END},
		{&ownsandv1.RequestAccepted{}, ownsandv1.DataFrameKind_DATA_FRAME_KIND_REQUEST_ACCEPTED},
		{&ownsandv1.ExecRequest{SandboxId: sandboxID, ExecId: sandboxID, Command: []string{"/bin/true"}, Timeout: durationpb.New(time.Second)}, ownsandv1.DataFrameKind_DATA_FRAME_KIND_EXEC_REQUEST},
		{&ownsandv1.AttachExecRequest{ExecId: sandboxID, StdoutOffset: 10, StderrOffset: 20}, ownsandv1.DataFrameKind_DATA_FRAME_KIND_EXEC_ATTACH_REQUEST},
		{&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Offset: 5, Data: []byte("hi")}}}, ownsandv1.DataFrameKind_DATA_FRAME_KIND_EXEC_EVENT},
		{&ownsandv1.ReadFileRequest{ReadId: sandboxID, Path: "/etc/hosts"}, ownsandv1.DataFrameKind_DATA_FRAME_KIND_FILE_READ_REQUEST},
		{&ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_Chunk{Chunk: &ownsandv1.FileChunk{Data: []byte("x")}}}, ownsandv1.DataFrameKind_DATA_FRAME_KIND_FILE_READ_EVENT},
		{&ownsandv1.WriteFileRequest{WriteId: sandboxID, Data: []byte("abc")}, ownsandv1.DataFrameKind_DATA_FRAME_KIND_FILE_WRITE_CHUNK},
		{&ownsandv1.WriteFileResponse{WriteId: sandboxID, Length: 3}, ownsandv1.DataFrameKind_DATA_FRAME_KIND_FILE_WRITE_RESULT},
		{&ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_PERMISSION_DENIED}, ownsandv1.DataFrameKind_DATA_FRAME_KIND_ERROR},
	}
}

// samplePayloads returns one payload of every kind.
func samplePayloads() []proto.Message {
	samples := sampleFrames()
	payloads := make([]proto.Message, 0, len(samples))
	for _, sample := range samples {
		payloads = append(payloads, sample.payload)
	}
	return payloads
}

func frameFor(t testing.TB, payload proto.Message) *ownsandv1.DataFrame {
	t.Helper()
	f, err := NewFrame(1, sandboxID, payload)
	if err != nil {
		t.Fatal(err)
	}
	if IsConnectionKind(f.GetKind()) {
		f.StreamId = 0
		f.SandboxId = ""
	}
	return f
}

func TestNewFrameCoversEveryKind(t *testing.T) {
	t.Parallel()
	unspecified := ownsandv1.DataFrameKind_DATA_FRAME_KIND_UNSPECIFIED
	values := unspecified.Descriptor().Values()
	wantKinds := make([]ownsandv1.DataFrameKind, 0, values.Len())
	for i := range values.Len() {
		kind := ownsandv1.DataFrameKind(values.Get(i).Number())
		if kind != unspecified {
			wantKinds = append(wantKinds, kind)
		}
	}
	slices.Sort(wantKinds)
	if got := AllKinds(); !slices.Equal(got, wantKinds) {
		t.Errorf("AllKinds() = %v, want %v", got, wantKinds)
	}

	seen := map[ownsandv1.DataFrameKind]bool{}
	for _, sample := range sampleFrames() {
		payload := sample.payload
		f := frameFor(t, payload)
		if f.GetKind() == unspecified {
			t.Fatalf("%T gave no kind", payload)
		}
		if f.GetKind() != sample.want {
			t.Fatalf("%T: kind = %s, want %s", payload, f.GetKind(), sample.want)
		}
		if got := PayloadKind(f); got != sample.want {
			t.Fatalf("%T: PayloadKind = %s, want %s", payload, got, sample.want)
		}
		if err := ValidateFrame(f); err != nil {
			t.Fatalf("%T: %v", payload, err)
		}
		seen[f.GetKind()] = true
	}
	for _, kind := range wantKinds {
		if !seen[kind] {
			t.Errorf("kind %s not produced", kind)
		}
	}
	if _, err := NewFrame(1, sandboxID, &ownsandv1.Sandbox{}); !errors.Is(err, ErrMalformedFrame) {
		t.Fatalf("non-payload type: %v", err)
	}
	// A typed nil message is an absent payload, not an empty one.
	for _, sample := range sampleFrames() {
		typedNil := reflect.Zero(reflect.TypeOf(sample.payload)).Interface().(proto.Message)
		if f, err := NewFrame(1, sandboxID, typedNil); !errors.Is(err, ErrMalformedFrame) || f != nil {
			t.Errorf("typed nil %T: frame = %v, err = %v", typedNil, f, err)
		}
	}
}

// supportedKindsFrame builds a SUPPORTED_FRAME_KINDS announcement by hand,
// with a fixed literal kind list. It deliberately avoids frameFor,
// MustNewFrame and IsConnectionKind so that a regression in the connection-kind
// classifier cannot move the fixture and the validator together.
func supportedKindsFrame(streamID uint64, sandbox string) *ownsandv1.DataFrame {
	return &ownsandv1.DataFrame{
		StreamId:  streamID,
		SandboxId: sandbox,
		Kind:      ownsandv1.DataFrameKind_DATA_FRAME_KIND_SUPPORTED_FRAME_KINDS,
		Payload: &ownsandv1.DataFrame_SupportedFrameKinds{
			SupportedFrameKinds: &ownsandv1.SupportedFrameKinds{
				Kinds: []ownsandv1.DataFrameKind{
					ownsandv1.DataFrameKind_DATA_FRAME_KIND_RELAY_STREAM_OPEN,
					ownsandv1.DataFrameKind_DATA_FRAME_KIND_RELAY_KEEPALIVE,
					ownsandv1.DataFrameKind_DATA_FRAME_KIND_EXEC_REQUEST,
				},
			},
		},
	}
}

func TestValidateFrame(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		frame *ownsandv1.DataFrame
		want  error
	}{
		{"unspecified", &ownsandv1.DataFrame{StreamId: 1}, ErrMalformedFrame},
		{"kind without payload", &ownsandv1.DataFrame{StreamId: 1, Kind: ownsandv1.DataFrameKind_DATA_FRAME_KIND_EXEC_EVENT}, ErrMalformedFrame},
		{"kind mismatch", &ownsandv1.DataFrame{StreamId: 1, Kind: ownsandv1.DataFrameKind_DATA_FRAME_KIND_EXEC_EVENT, Payload: &ownsandv1.DataFrame_RequestAccepted{RequestAccepted: &ownsandv1.RequestAccepted{}}}, ErrMalformedFrame},
		{"keepalive on a stream", MustNewFrame(3, "", &ownsandv1.RelayKeepalive{}), ErrMalformedFrame},
		{"keepalive with sandbox", MustNewFrame(0, sandboxID, &ownsandv1.RelayKeepalive{}), ErrMalformedFrame},
		{"typed nil exec request", &ownsandv1.DataFrame{StreamId: 1, Kind: ownsandv1.DataFrameKind_DATA_FRAME_KIND_EXEC_REQUEST, Payload: (*ownsandv1.DataFrame_ExecRequest)(nil)}, ErrMalformedFrame},
		{"typed nil keepalive", &ownsandv1.DataFrame{StreamId: 0, Kind: ownsandv1.DataFrameKind_DATA_FRAME_KIND_RELAY_KEEPALIVE, Payload: (*ownsandv1.DataFrame_RelayKeepalive)(nil)}, ErrMalformedFrame},
		{"nil exec request in wrapper", &ownsandv1.DataFrame{StreamId: 1, Kind: ownsandv1.DataFrameKind_DATA_FRAME_KIND_EXEC_REQUEST, Payload: &ownsandv1.DataFrame_ExecRequest{}}, ErrMalformedFrame},
		{"nil keepalive in wrapper", &ownsandv1.DataFrame{Kind: ownsandv1.DataFrameKind_DATA_FRAME_KIND_RELAY_KEEPALIVE, Payload: &ownsandv1.DataFrame_RelayKeepalive{}}, ErrMalformedFrame},
		{"present exec request", &ownsandv1.DataFrame{StreamId: 1, Kind: ownsandv1.DataFrameKind_DATA_FRAME_KIND_EXEC_REQUEST, Payload: &ownsandv1.DataFrame_ExecRequest{ExecRequest: &ownsandv1.ExecRequest{}}}, nil},
		{"payload on stream 0", MustNewFrame(0, sandboxID, &ownsandv1.ExecEvent{}), ErrMalformedFrame},
		{"supported kinds on a stream", supportedKindsFrame(3, ""), ErrMalformedFrame},
		{"supported kinds with sandbox", supportedKindsFrame(0, sandboxID), ErrMalformedFrame},
		{"supported kinds on a stream with sandbox", supportedKindsFrame(3, sandboxID), ErrMalformedFrame},
		{"supported kinds on stream 0 without sandbox", supportedKindsFrame(0, ""), nil},
	}
	for _, tc := range cases {
		if err := ValidateFrame(tc.frame); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}
	if got := PayloadKind(&ownsandv1.DataFrame{Payload: (*ownsandv1.DataFrame_ExecRequest)(nil)}); got != ownsandv1.DataFrameKind_DATA_FRAME_KIND_UNSPECIFIED {
		t.Errorf("typed nil PayloadKind = %s", got)
	}
	if err := ValidateFrame(MustNewFrame(0, "", &ownsandv1.RelayKeepalive{})); err != nil {
		t.Errorf("populated keepalive: %v", err)
	}
	var unknown *UnknownKindError
	err := ValidateFrame(&ownsandv1.DataFrame{StreamId: 4, Kind: ownsandv1.DataFrameKind(99)})
	if !errors.As(err, &unknown) || unknown.StreamID != 4 {
		t.Fatalf("unknown kind: %v", err)
	}
}

func TestConsumesCredit(t *testing.T) {
	t.Parallel()
	credit := map[ownsandv1.DataFrameKind]bool{}
	for _, kind := range AllKinds() {
		credit[kind] = ConsumesCredit(kind)
	}
	want := []ownsandv1.DataFrameKind{
		ownsandv1.DataFrameKind_DATA_FRAME_KIND_EXEC_REQUEST,
		ownsandv1.DataFrameKind_DATA_FRAME_KIND_EXEC_ATTACH_REQUEST,
		ownsandv1.DataFrameKind_DATA_FRAME_KIND_FILE_READ_REQUEST,
		ownsandv1.DataFrameKind_DATA_FRAME_KIND_EXEC_EVENT,
		ownsandv1.DataFrameKind_DATA_FRAME_KIND_FILE_READ_EVENT,
		ownsandv1.DataFrameKind_DATA_FRAME_KIND_FILE_WRITE_CHUNK,
		ownsandv1.DataFrameKind_DATA_FRAME_KIND_FILE_WRITE_RESULT,
	}
	for _, kind := range want {
		if !credit[kind] {
			t.Errorf("%s does not consume credit", kind)
		}
		delete(credit, kind)
	}
	for kind, uses := range credit {
		if uses {
			t.Errorf("%s consumes credit", kind)
		}
	}
	accepted := MustNewFrame(1, sandboxID, &ownsandv1.RequestAccepted{})
	if FrameCost(accepted) != 0 {
		t.Fatal("request accepted frame has a cost")
	}
	event := MustNewFrame(1, sandboxID, &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Keepalive{Keepalive: &ownsandv1.Keepalive{}}})
	if FrameCost(event) != int64(proto.Size(event)) {
		t.Fatal("exec event cost is not its encoded size")
	}
}

// protocolChunk is the largest file chunk the protocol contract allows (1 MiB).
// It is a literal, independent of MaxFileChunkSize, so that shrinking
// MaxFileChunkSize makes the tests below fail instead of shrinking their payload.
const protocolChunk = 1 << 20

// maxChunkFrame returns a frame with the largest file chunk.
func maxChunkFrame() *ownsandv1.DataFrame {
	return MustNewFrame(7, sandboxID, &ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_Chunk{
		Chunk: &ownsandv1.FileChunk{Offset: 1 << 40, Data: bytes.Repeat([]byte{0xab}, protocolChunk)},
	}})
}

func TestMaxFileChunkFitsInFrame(t *testing.T) {
	t.Parallel()
	if MaxFileChunkSize < protocolChunk {
		t.Fatalf("MaxFileChunkSize = %d, want at least %d", MaxFileChunkSize, protocolChunk)
	}
	f := maxChunkFrame()
	if err := CheckFrameSize(f); err != nil {
		t.Fatal(err)
	}
	write := MustNewFrame(7, sandboxID, &ownsandv1.WriteFileRequest{
		OrganizationId: sandboxID, SandboxId: sandboxID, WriteId: sandboxID,
		Path: "/" + strings.Repeat("p", 4096), BindingSalt: make([]byte, 32), Offset: 1 << 40,
		Data:   bytes.Repeat([]byte{1}, protocolChunk),
		Finish: &ownsandv1.WriteFileFinish{SizeBytes: 1 << 40, Mode: 0o644},
	})
	if err := CheckFrameSize(write); err != nil {
		t.Fatal(err)
	}
	encoded, err := MarshalFrame(write)
	if err != nil {
		t.Fatal(err)
	}
	if len(encoded) > MaxFrameSize {
		t.Fatalf("encoded write frame is %d bytes, MaxFrameSize is %d", len(encoded), MaxFrameSize)
	}
	if _, err := EncodeMessages(write); err != nil {
		t.Fatal(err)
	}
}

func TestOversizedFrameRejected(t *testing.T) {
	t.Parallel()
	f := MustNewFrame(7, sandboxID, &ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_Chunk{
		Chunk: &ownsandv1.FileChunk{Data: make([]byte, MaxFrameSize)},
	}})
	if _, err := MarshalFrame(f); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("MarshalFrame: %v", err)
	}
	if _, err := AppendFrame(nil, f); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("AppendFrame: %v", err)
	}
	if _, err := UnmarshalFrame(make([]byte, MaxFrameSize+1)); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("UnmarshalFrame: %v", err)
	}
}

func TestEncodeMessagesSplitsAndDecoderReassembles(t *testing.T) {
	t.Parallel()
	// wireLimit is deliberately an independent literal: the data path contract
	// fixes WebRTC data channel messages at 16 KiB. Bounding messages by
	// MaxDataChannelMessageSize alone would pass if that constant were raised,
	// because the encoder splits by the same constant.
	const wireLimit = 16 * 1024
	if MaxDataChannelMessageSize != wireLimit {
		t.Fatalf("MaxDataChannelMessageSize = %d, want %d", MaxDataChannelMessageSize, wireLimit)
	}
	f := maxChunkFrame()
	messages, err := EncodeMessages(f)
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, m := range messages {
		if len(m) == 0 || len(m) > wireLimit {
			t.Fatalf("message size %d, want 1..%d", len(m), wireLimit)
		}
		total += len(m)
	}
	size := proto.Size(f)
	if total != size+protowire.SizeVarint(uint64(size)) {
		t.Fatalf("total %d, frame %d", total, size)
	}
	d := NewDecoder()
	var got []*ownsandv1.DataFrame
	for i, m := range messages {
		frames, err := d.Push(m)
		if err != nil {
			t.Fatal(err)
		}
		if i < len(messages)-1 && len(frames) != 0 {
			t.Fatal("frame completed early")
		}
		got = append(got, frames...)
	}
	if len(got) != 1 || !proto.Equal(got[0], f) {
		t.Fatalf("reassembled %d frames", len(got))
	}
	if d.Buffered() != 0 {
		t.Fatalf("buffered %d", d.Buffered())
	}
}

func TestDecoderRejectsDeclaredOversizeBeforeBuffering(t *testing.T) {
	t.Parallel()
	d := NewDecoder()
	header := protowire.AppendVarint(nil, MaxFrameSize+1)
	frames, err := d.Push(header)
	if !errors.Is(err, ErrFrameTooLarge) || len(frames) != 0 {
		t.Fatalf("err = %v", err)
	}
	if d.Buffered() != 0 {
		t.Fatalf("buffered %d after rejection", d.Buffered())
	}
	if _, err := d.Push([]byte{0}); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("decoder recovered after error: %v", err)
	}
	if !errors.Is(d.Err(), ErrFrameTooLarge) {
		t.Fatal("Err() lost the error")
	}
	// A declared length exactly at the limit is accepted and buffered.
	d = NewDecoder()
	if _, err := d.Push(protowire.AppendVarint(nil, MaxFrameSize)); err != nil {
		t.Fatal(err)
	}
}

func TestDecoderMalformedInput(t *testing.T) {
	t.Parallel()
	d := NewDecoder()
	if _, err := d.Push(bytes.Repeat([]byte{0xff}, 11)); !errors.Is(err, ErrMalformedStream) {
		t.Fatalf("long varint: %v", err)
	}
	d = NewDecoder()
	// Length 2 followed by an invalid protobuf (field 0).
	if _, err := d.Push([]byte{2, 0x00, 0x00}); !errors.Is(err, ErrMalformedFrame) {
		t.Fatalf("bad body: %v", err)
	}
}

func TestDecoderZeroLengthFrame(t *testing.T) {
	t.Parallel()
	d := NewDecoder()
	frames, err := d.Push([]byte{0})
	if err != nil || len(frames) != 1 {
		t.Fatalf("frames %d err %v", len(frames), err)
	}
	if err := ValidateFrame(frames[0]); !errors.Is(err, ErrMalformedFrame) {
		t.Fatalf("empty frame validated: %v", err)
	}
}

// TestCodecRandomSplits encodes many frames into one byte stream, cuts it at
// random points and checks that the decoder returns the same frames.
func TestCodecRandomSplits(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(1, 2))
	for round := 0; round < 200; round++ {
		var stream []byte
		var want []*ownsandv1.DataFrame
		n := 1 + rng.IntN(20)
		for i := 0; i < n; i++ {
			payloads := samplePayloads()
			f := frameFor(t, payloads[rng.IntN(len(payloads))])
			if rng.IntN(4) == 0 {
				f = MustNewFrame(uint64(i+1), sandboxID, &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stderr{
					Stderr: &ownsandv1.ExecOutput{Offset: int64(rng.Uint32()), Data: randomBytes(rng, rng.IntN(70_000))},
				}})
			}
			var err error
			stream, err = AppendFrame(stream, f)
			if err != nil {
				t.Fatal(err)
			}
			want = append(want, f)
		}
		d := NewDecoder()
		var got []*ownsandv1.DataFrame
		for len(stream) > 0 {
			cut := min(len(stream), 1+rng.IntN(3*MaxDataChannelMessageSize))
			frames, err := d.Push(stream[:cut])
			if err != nil {
				t.Fatalf("round %d: %v", round, err)
			}
			got = append(got, frames...)
			stream = stream[cut:]
		}
		if len(got) != len(want) {
			t.Fatalf("round %d: got %d frames, want %d", round, len(got), len(want))
		}
		for i := range want {
			if !proto.Equal(got[i], want[i]) {
				t.Fatalf("round %d frame %d differs", round, i)
			}
		}
	}
}

// TestDecoderRandomBytes feeds random byte streams to the decoder. It must
// never panic and never buffer more than one maximum frame.
func TestDecoderRandomBytes(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(3, 4))
	for round := 0; round < 2000; round++ {
		d := NewDecoder()
		for i := 0; i < 8; i++ {
			_, err := d.Push(randomBytes(rng, rng.IntN(64)))
			if d.Buffered() > MaxFrameSize+maxVarintLen {
				t.Fatalf("buffered %d", d.Buffered())
			}
			if err != nil {
				break
			}
		}
	}
}

func FuzzDecoder(f *testing.F) {
	stream, _ := AppendFrame(nil, MustNewFrame(1, sandboxID, &ownsandv1.ExecEvent{}))
	f.Add(stream, 3)
	f.Add([]byte{0xff, 0xff, 0xff}, 1)
	f.Fuzz(func(t *testing.T, data []byte, cut int) {
		d := NewDecoder()
		if cut <= 0 {
			cut = 1
		}
		for len(data) > 0 {
			n := min(cut, len(data))
			if _, err := d.Push(data[:n]); err != nil {
				return
			}
			data = data[n:]
		}
	})
}

func randomBytes(rng *rand.Rand, n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(rng.Uint32())
	}
	return b
}

func TestSplitMessages(t *testing.T) {
	t.Parallel()
	if got := SplitMessages(nil, 4); len(got) != 0 {
		t.Fatalf("empty stream gave %d messages", len(got))
	}
	got := SplitMessages([]byte("abcdefghij"), 4)
	if len(got) != 3 || string(got[0]) != "abcd" || string(got[2]) != "ij" {
		t.Fatalf("got %q", got)
	}
	// Appending to one message must not overwrite the next.
	got[0] = append(got[0], 'Z')
	if string(got[1]) != "efgh" {
		t.Fatalf("messages share capacity: %q", got[1])
	}
}

func TestSplitMessagesHugeMaxSize(t *testing.T) {
	t.Parallel()
	// len+maxSize-1 would overflow int for this limit.
	stream := []byte("ab")
	got := SplitMessages(stream, math.MaxInt)
	if len(got) != 1 || string(got[0]) != "ab" || cap(got[0]) != 2 {
		t.Fatalf("got %q cap %d", got, cap(got[0]))
	}
	if &got[0][0] != &stream[0] {
		t.Fatal("message does not share the input memory")
	}
}

func TestSplitMessagesBoundaries(t *testing.T) {
	t.Parallel()
	// Exact division leaves no empty trailing message.
	got := SplitMessages([]byte("abcd"), 2)
	if len(got) != 2 || string(got[0]) != "ab" || string(got[1]) != "cd" {
		t.Fatalf("got %q", got)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("zero maxSize did not panic")
		}
	}()
	SplitMessages([]byte("ab"), 0)
}

func TestSendWindow(t *testing.T) {
	t.Parallel()
	w, err := NewSendWindow(100)
	if err != nil {
		t.Fatal(err)
	}
	if !w.TryConsume(60) || w.TryConsume(41) || w.Available() != 40 {
		t.Fatalf("available %d", w.Available())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := w.Consume(ctx, 50); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Consume without credit: %v", err)
	}
	synctest.Test(t, func(t *testing.T) {
		if err := exerciseSendWindowWakeup(); err != nil {
			t.Fatal(err)
		}
	})
	for _, bad := range []int64{0, -1} {
		if err := w.Add(bad); !errors.Is(err, ErrInvalidWindowUpdate) {
			t.Fatalf("Add(%d): %v", bad, err)
		}
	}
	if err := w.Add(MaxWindowSize + 1); !errors.Is(err, ErrInvalidWindowUpdate) {
		t.Fatalf("overflow: %v", err)
	}
	if _, err := NewSendWindow(-1); err == nil {
		t.Fatal("negative initial window accepted")
	}
}

// exerciseSendWindowWakeup runs the wakeup scenario of TestSendWindow and
// must run inside a synctest bubble so that the window's channels belong to
// the bubble. It leaves 40 credits, starts a consumer that requests 50 and
// waits until that consumer is durably blocked. It then
// adds 10 credits and expects the consumer to finish with nil error and
// zero credits left. It returns an error that describes the first violation.
// On every return it cancels the consumer's context and joins the consumer
// goroutine, so a missed wake-up never leaves a goroutine running.
func exerciseSendWindowWakeup() error {
	w, err := NewSendWindow(100)
	if err != nil {
		return err
	}
	if !w.TryConsume(60) || w.Available() != 40 {
		return fmt.Errorf("available %d, want 40", w.Available())
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	var worker sync.WaitGroup
	worker.Add(1)
	go func() {
		defer worker.Done()
		done <- w.Consume(ctx, 50)
	}()
	defer func() {
		cancel()
		worker.Wait()
	}()

	// Every goroutine in the bubble is blocked after Wait, so the consumer
	// has reached its wait for credit and has not returned.
	synctest.Wait()
	select {
	case err := <-done:
		return fmt.Errorf("consumer returned before the window update: %v", err)
	default:
	}
	if err := w.Add(10); err != nil {
		return err
	}
	synctest.Wait()
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("consumer failed after the window update: %w", err)
		}
	default:
		return errors.New("consumer not woken by a window update")
	}
	if got := w.Available(); got != 0 {
		return fmt.Errorf("available %d after consume, want 0", got)
	}
	return nil
}

func TestSendWindowAddRejectsOverflowingIncrement(t *testing.T) {
	t.Parallel()
	w, err := NewSendWindow(1)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Add(math.MaxInt64); !errors.Is(err, ErrInvalidWindowUpdate) {
		t.Fatalf("Add(MaxInt64): %v", err)
	}
	if w.Available() != 1 {
		t.Fatalf("available %d after rejected update", w.Available())
	}
	if err := w.Add(MaxWindowSize - 1); err != nil {
		t.Fatal(err)
	}
	if err := w.Add(1); !errors.Is(err, ErrInvalidWindowUpdate) {
		t.Fatalf("Add past cap: %v", err)
	}
	if w.Available() != MaxWindowSize {
		t.Fatalf("available %d, want cap", w.Available())
	}
}

func TestSendWindowConsumeEndedContext(t *testing.T) {
	t.Parallel()
	w, err := NewSendWindow(100)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := w.Consume(ctx, 40); !errors.Is(err, context.Canceled) {
		t.Fatalf("Consume with canceled context: %v", err)
	}
	if w.Available() != 100 {
		t.Fatalf("available %d, credit deducted for canceled context", w.Available())
	}
	if err := w.Consume(context.Background(), 40); err != nil || w.Available() != 60 {
		t.Fatalf("active consume: %v, available %d", err, w.Available())
	}

	synctest.Test(t, func(t *testing.T) {
		waiter, err := NewSendWindow(10)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		gate := &sendWindowWakeContext{
			Context: ctx,
			arm:     make(chan struct{}, 1),
			entered: make(chan struct{}),
			release: make(chan struct{}),
		}
		release := sync.OnceFunc(func() { close(gate.release) })
		done := make(chan error, 1)
		go func() {
			defer close(done)
			done <- waiter.Consume(gate, 50)
		}()
		defer func() {
			cancel()
			release()
			for range done {
			}
		}()

		synctest.Wait()
		select {
		case err := <-done:
			t.Fatalf("Consume returned before credit update: %v", err)
		default:
		}

		// Keep the context live until the credit update wakes Consume and
		// it reaches the next context check.
		gate.arm <- struct{}{}
		if err := waiter.Add(100); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		select {
		case err := <-done:
			t.Fatalf("Consume returned before the post-wake context check: %v", err)
		case <-gate.entered:
		default:
			t.Fatal("credit update did not wake Consume into its next context check")
		}

		cancel()
		release()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled waiter: %v", err)
		}
		if got := waiter.Available(); got != 110 {
			t.Fatalf("available %d, want 110", got)
		}
	})
}

// sendWindowWakeContext pauses the first Err call after the test arms it.
type sendWindowWakeContext struct {
	context.Context
	arm     chan struct{}
	entered chan struct{}
	release chan struct{}
}

func (ctx *sendWindowWakeContext) Err() error {
	select {
	case <-ctx.arm:
		close(ctx.entered)
		<-ctx.release
	default:
	}
	return ctx.Context.Err()
}

func TestReceiveWindow(t *testing.T) {
	t.Parallel()
	if _, err := NewReceiveWindow(MinWindowSize - 1); err == nil {
		t.Fatal("window below one maximum frame accepted")
	}
	w, err := NewReceiveWindow(2 * MinWindowSize)
	if err != nil {
		t.Fatal(err)
	}
	if w.InitialWindow() != 2*MinWindowSize {
		t.Fatal("initial window")
	}
	if err := w.Receive(MinWindowSize); err != nil {
		t.Fatal(err)
	}
	if err := w.Receive(MinWindowSize); err != nil {
		t.Fatal(err)
	}
	if err := w.Receive(1); !errors.Is(err, ErrWindowExceeded) {
		t.Fatalf("over window: %v", err)
	}
	if w.Outstanding() != 0 || w.Buffered() != 2*MinWindowSize {
		t.Fatalf("outstanding %d buffered %d", w.Outstanding(), w.Buffered())
	}
	inc, err := w.Release(1000)
	if err != nil || inc != 1000 {
		t.Fatalf("release: %d %v", inc, err)
	}
	if w.Outstanding()+w.Buffered() != w.InitialWindow() {
		t.Fatal("invariant broken")
	}
	if _, err := w.Release(w.Buffered() + 1); err == nil {
		t.Fatal("over-release accepted")
	}
}

func TestCheckOperationID(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	idAt := func(at time.Time) string {
		id, err := uuidv7.FromTime(at, nil)
		if err != nil {
			t.Fatal(err)
		}
		return id.String()
	}
	// Use the documented limits so changes to the admission constants fail this test.
	cases := []struct {
		name   string
		id     string
		code   ownsandv1.ErrorCode
		reason AdmissionReason
	}{
		{"now", idAt(now), 0, 0},
		{"just under 15 minutes", idAt(now.Add(-15*time.Minute + time.Millisecond)), 0, 0},
		{"exactly 15 minutes", idAt(now.Add(-15 * time.Minute)), ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, AdmissionReasonExpired},
		{"an hour old", idAt(now.Add(-time.Hour)), ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, AdmissionReasonExpired},
		{"exactly 5 minutes ahead", idAt(now.Add(5 * time.Minute)), 0, 0},
		{"over 5 minutes ahead", idAt(now.Add(5*time.Minute + time.Millisecond)), ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, AdmissionReasonFuture},
		{"far future saturates the age", idAt(time.Date(2500, 1, 1, 0, 0, 0, 0, time.UTC)), ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, AdmissionReasonFuture},
		{"not a UUID", "exec-1", ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, AdmissionReasonInvalid},
		{"UUID v4", "0192f4b6-7c3a-4def-8abc-0123456789ab", ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, AdmissionReasonInvalid},
	}
	for _, tc := range cases {
		err := CheckOperationID(tc.id, now)
		if tc.code == 0 {
			if err != nil {
				t.Errorf("%s: %v", tc.name, err)
			}
			continue
		}
		var ae *AdmissionError
		if !errors.As(err, &ae) || ae.Code != tc.code || ae.Reason != tc.reason {
			t.Errorf("%s: err = %v", tc.name, err)
			continue
		}
		if detail := ae.Detail(); detail.GetCode() != tc.code || detail.GetMessage() == "" {
			t.Errorf("%s: detail %v", tc.name, detail)
		}
	}
}
