// SPDX-License-Identifier: Apache-2.0

package metering

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"slices"
	"testing"
)

func TestAudioEstimate(t *testing.T) {
	// Mono 8-bit PCM at 8 kHz with eight sample frames.
	const format = "WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x40\x1f\x00\x00\x40\x1f\x00\x00\x01\x00\x08\x00"
	const samples = "data\x08\x00\x00\x00abcdefgh"
	const empty = "data\x00\x00\x00\x00"
	wav := func(chunks string) []byte {
		raw := []byte("RIFF\x00\x00\x00\x00" + format + chunks)
		binary.LittleEndian.PutUint32(raw[4:8], uint32(len(raw)-8))
		return raw
	}
	data := wav(samples)
	p := Price{AudioSecondUSD: "0.0015", InputUSD: "0.001"}
	quote := func(raw []byte) Quote {
		encoded := base64.StdEncoding.EncodeToString(raw)
		body := []byte(`{"input":[{"type":"input_audio","input_audio":{"format":"wav","data":"` + encoded + `"}}]}`)
		return Estimate(body, 0, p)
	}
	if got := quote(data); !got.Known || got.Expected != 2 || got.AudioMS != 1 {
		t.Fatal(got)
	}
	if got := quote(wav(samples + samples)); !got.Known || got.Incomplete || got.AudioMS != 2 {
		t.Fatal(got)
	}
	for _, test := range []struct{ name, chunks string }{
		{"only empty data", empty},
		{"leading empty data", empty + samples},
		{"trailing empty data", samples + empty},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := quote(wav(test.chunks))
			attachment := slices.ContainsFunc(got.Components, func(c Component) bool {
				return c.Name == "attachment" && c.Accuracy == Unavailable
			})
			if got.Known || !got.Incomplete || got.AudioMS != 0 || !attachment {
				t.Fatalf("want an unavailable attachment with no measured duration, got %+v", got)
			}
		})
	}
	for _, raw := range [][]byte{data[:30], data[:len(data)-1], append(data, 0), []byte("unknown")} {
		got := quote(raw)
		if got.Known || !got.Incomplete {
			t.Fatal(got)
		}
		wire, _ := json.Marshal(got.Usage)
		var restored Usage
		if err := json.Unmarshal(wire, &restored); err != nil {
			t.Fatal(err)
		}
		if _, ok := Cost(restored, p); ok {
			t.Fatal("incomplete usage treated as a known charge")
		}
		restored.ChargeUSD = "0.12"
		if n, ok := Cost(restored, p); !ok || n != 120000 {
			t.Fatal(n, ok)
		}
	}
}
