// SPDX-License-Identifier: Apache-2.0

package loglevel

import (
	"log/slog"
	"testing"
)

func TestParse(t *testing.T) {
	t.Parallel()
	valid := map[string]slog.Level{
		"debug": slog.LevelDebug,
		"DEBUG": slog.LevelDebug,
		"info":  slog.LevelInfo,
		"iNfO":  slog.LevelInfo,
		"Warn":  slog.LevelWarn,
		"warn":  slog.LevelWarn,
		"Error": slog.LevelError,
		"ERROR": slog.LevelError,
	}
	for value, want := range valid {
		got, err := Parse(value)
		if err != nil {
			t.Errorf("Parse(%q) error: %v", value, err)
			continue
		}
		if got != want {
			t.Errorf("Parse(%q) = %v, want %v", value, got, want)
		}
	}
	invalid := []string{
		"",
		" info",
		"info ",
		"verbose",
		"ınfo",   // dotless i uppercases to I under Unicode mapping
		"ınfo+1", // dotless i plus offset
		"İNFO",   // capital I with dot above is not an ASCII letter
		"Kerror", // Kelvin sign is not an ASCII letter
		"info+1",
		"warn-2",
		"debug+0",
		"error-4",
		"info\x00",
	}
	for _, value := range invalid {
		if got, err := Parse(value); err == nil {
			t.Errorf("Parse(%q) = %v, want an error", value, got)
		}
	}
}

func TestNameSlogLevel(t *testing.T) {
	t.Parallel()
	for name, want := range map[Name]slog.Level{
		Debug: slog.LevelDebug,
		Info:  slog.LevelInfo,
		Warn:  slog.LevelWarn,
		Error: slog.LevelError,
		"":    slog.LevelInfo,
	} {
		if got := name.SlogLevel(); got != want {
			t.Errorf("%q.SlogLevel() = %v, want %v", name, got, want)
		}
	}
}

func TestParseName(t *testing.T) {
	t.Parallel()
	if got, err := ParseName("iNfO"); err != nil || got != Info {
		t.Errorf("ParseName(iNfO) = %q, %v, want %q", got, err, Info)
	}
	if got, err := ParseName("İNFO"); err == nil || got != "" {
		t.Errorf("ParseName(İNFO) = %q, %v, want an error and no name", got, err)
	}
}
