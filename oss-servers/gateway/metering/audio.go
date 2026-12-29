// SPDX-License-Identifier: Apache-2.0

package metering

import (
	"encoding/base64"
	"encoding/binary"
	"io"
	"strings"
)

// MayChargeAudio reports whether the duration can affect the charge.
func (p Price) MayChargeAudio() bool {
	return !p.Free && rateMayCharge(p.AudioSecondUSD)
}

func (u Usage) withWAVCheck(checked bool) Usage {
	// Older estimates can include a short duration from a WAV with an empty
	// data chunk, or omit the duration altogether. Neither fact can establish
	// the duration without the original audio, which the gateway does not keep.
	if !checked && (u.AudioMS > 0 || u.Incomplete) {
		u.AudioUnmeasured = true
	}
	return u
}

// wavDuration reads inline PCM without retaining decoded samples. Do not
// estimate time from compressed byte counts or follow external URLs.
func wavDuration(part map[string]any) (int64, bool) {
	format, _ := part["format"].(string)
	data, _ := part["data"].(string)
	if format != "wav" || data == "" {
		return 0, false
	}
	r := base64.NewDecoder(base64.StdEncoding, strings.NewReader(data))
	var header [12]byte
	if _, err := io.ReadFull(r, header[:]); err != nil || string(header[:4]) != "RIFF" || string(header[8:]) != "WAVE" {
		return 0, false
	}
	order := binary.LittleEndian
	remaining := int64(order.Uint32(header[4:8])) - 4
	var frameBytes, sampleRate, samples int64
	for remaining >= 8 {
		var chunk [8]byte
		if _, err := io.ReadFull(r, chunk[:]); err != nil {
			return 0, false
		}
		n := int64(order.Uint32(chunk[4:]))
		padded := n + n%2
		remaining -= 8 + padded
		if remaining < 0 {
			return 0, false
		}
		switch string(chunk[:4]) {
		case "fmt ":
			var f [16]byte
			if n < 16 || sampleRate != 0 {
				return 0, false
			}
			if _, err := io.ReadFull(r, f[:]); err != nil || order.Uint16(f[:2]) != 1 {
				return 0, false
			}
			channels := int64(order.Uint16(f[2:4]))
			sampleRate = int64(order.Uint32(f[4:8]))
			frameBytes = int64(order.Uint16(f[12:14]))
			bits := int64(order.Uint16(f[14:]))
			if frameBytes == 0 || sampleRate == 0 || channels*bits != frameBytes*8 || int64(order.Uint32(f[8:12])) != sampleRate*frameBytes {
				return 0, false
			}
			padded -= 16
		case "data":
			if n == 0 || frameBytes == 0 || n%frameBytes != 0 {
				return 0, false
			}
			samples += n / frameBytes
		}
		if _, err := io.CopyN(io.Discard, r, padded); err != nil {
			return 0, false
		}
	}
	var extra [1]byte
	if _, err := io.ReadFull(r, extra[:]); err != io.EOF || remaining != 0 || samples == 0 {
		return 0, false
	}
	return (samples*1000 + sampleRate - 1) / sampleRate, true
}
