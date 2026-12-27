// SPDX-License-Identifier: Apache-2.0

// Package loglevel parses the log level names that the command-line programs
// and the servers accept. It is stricter than slog.Level.UnmarshalText, which
// folds case with Unicode mapping and also accepts offset forms such as
// "info+1".
package loglevel

import (
	"fmt"
	"log/slog"
)

// Name is one of the accepted log level names.
type Name string

const (
	Debug Name = "debug"
	Info  Name = "info"
	Warn  Name = "warn"
	Error Name = "error"
)

// SlogLevel converts the name to a slog level. A value that is not one of the
// four names, such as the zero value, is slog.LevelInfo.
func (n Name) SlogLevel() slog.Level {
	switch n {
	case Debug:
		return slog.LevelDebug
	case Warn:
		return slog.LevelWarn
	case Error:
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// ParseName converts a value to one of the names debug, info, warn and error.
// The match folds only the ASCII letters A-Z, so "INFO" and "iNfO" select
// info. Any other character makes the value not valid: a value that matches a
// level name only under Unicode case mapping, such as U+0131 (dotless i)
// followed by "nfo" or U+0130 followed by "NFO", and an offset form such as
// "info+1" or "warn-2" are rejected.
func ParseName(value string) (Name, error) {
	switch name := Name(asciiLower(value)); name {
	case Debug, Info, Warn, Error:
		return name, nil
	default:
		return "", fmt.Errorf("log level must be one of debug, info, warn, error; got %q", value)
	}
}

// Parse is ParseName with the result as a slog.Level.
func Parse(value string) (slog.Level, error) {
	name, err := ParseName(value)
	if err != nil {
		return 0, err
	}
	return name.SlogLevel(), nil
}

// asciiLower returns value with only the ASCII letters A-Z converted to lower
// case. It deliberately does not use strings.ToLower or strings.ToUpper,
// which apply Unicode case mapping.
func asciiLower(value string) string {
	b := []byte(value)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}
