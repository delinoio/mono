// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf16"
)

const (
	// mountPointReparseTag is IO_REPARSE_TAG_MOUNT_POINT. The Windows fixtures
	// take the value from golang.org/x/sys/windows; this copy lets the buffer
	// layout be tested on every platform.
	mountPointReparseTag uint32 = 0xA0000003
	// maxReparseDataSize is MAXIMUM_REPARSE_DATA_BUFFER_SIZE.
	maxReparseDataSize = 16 * 1024
	// reparseHeaderSize is the size of the tag, data length and reserved
	// fields that precede the reparse data.
	reparseHeaderSize = 8
	// mountPointFieldsSize is the size of the four name offset and length
	// fields that precede the path buffer of a mount point.
	mountPointFieldsSize = 8
)

// junctionSubstituteName returns the NT object name that a mount point stores
// for an absolute Windows path. It treats target literally: it does not clean,
// expand or unquote the path, so any character that is valid in a file name
// stays as written.
func junctionSubstituteName(target string) (string, error) {
	switch {
	case strings.HasPrefix(target, `\??\`):
		return target, nil
	case strings.HasPrefix(target, `\\?\`):
		return `\??\` + target[len(`\\?\`):], nil
	case strings.HasPrefix(target, `\\.\`):
		return "", fmt.Errorf("junction target %q is a device path", target)
	case strings.HasPrefix(target, `\\`):
		return `\??\UNC\` + target[2:], nil
	case len(target) >= 3 && isASCIILetter(target[0]) && target[1] == ':' && target[2] == '\\':
		return `\??\` + target, nil
	}
	return "", fmt.Errorf("junction target %q is not an absolute Windows path", target)
}

func isASCIILetter(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z'
}

// mountPointReparseBuffer encodes the REPARSE_DATA_BUFFER that
// FSCTL_SET_REPARSE_POINT needs to turn an empty directory into a junction
// that points to target. It builds the bytes by hand, so no shell and no
// platform struct layout is involved.
func mountPointReparseBuffer(target string) ([]byte, error) {
	if strings.ContainsRune(target, 0) {
		return nil, errors.New("junction target contains a NUL character")
	}
	substitute, err := junctionSubstituteName(target)
	if err != nil {
		return nil, err
	}
	subName := utf16.Encode([]rune(substitute))
	printName := utf16.Encode([]rune(target))

	// The path buffer holds both names, each followed by a NUL character.
	pathBytes := (len(subName) + 1 + len(printName) + 1) * 2
	dataLength := mountPointFieldsSize + pathBytes
	if reparseHeaderSize+dataLength > maxReparseDataSize {
		return nil, fmt.Errorf("junction target is too long: %d bytes of reparse data", reparseHeaderSize+dataLength)
	}

	buf := make([]byte, 0, reparseHeaderSize+dataLength)
	buf = binary.LittleEndian.AppendUint32(buf, mountPointReparseTag)
	buf = binary.LittleEndian.AppendUint16(buf, uint16(dataLength))
	buf = binary.LittleEndian.AppendUint16(buf, 0) // reserved
	buf = binary.LittleEndian.AppendUint16(buf, 0) // substitute name offset
	buf = binary.LittleEndian.AppendUint16(buf, uint16(len(subName)*2))
	buf = binary.LittleEndian.AppendUint16(buf, uint16((len(subName)+1)*2)) // print name offset
	buf = binary.LittleEndian.AppendUint16(buf, uint16(len(printName)*2))
	for _, name := range [][]uint16{subName, printName} {
		for _, unit := range name {
			buf = binary.LittleEndian.AppendUint16(buf, unit)
		}
		buf = binary.LittleEndian.AppendUint16(buf, 0)
	}
	return buf, nil
}

func TestMountPointReparseBufferLayout(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		target     string
		substitute string
	}{
		{name: "drive", target: `C:\dir\target`, substitute: `\??\C:\dir\target`},
		{name: "punctuation", target: `C:\t&^%(x)!\a b`, substitute: `\??\C:\t&^%(x)!\a b`},
		{name: "unc", target: `\\server\share\dir`, substitute: `\??\UNC\server\share\dir`},
		{name: "extended drive", target: `\\?\C:\dir`, substitute: `\??\C:\dir`},
		{name: "extended unc", target: `\\?\UNC\server\share`, substitute: `\??\UNC\server\share`},
		{name: "unicode", target: "C:\\dir\\\U0001F600é", substitute: "\\??\\C:\\dir\\\U0001F600é"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			buf, err := mountPointReparseBuffer(tc.target)
			if err != nil {
				t.Fatal(err)
			}
			if got := binary.LittleEndian.Uint32(buf[0:]); got != mountPointReparseTag {
				t.Errorf("tag = %#x, want %#x", got, mountPointReparseTag)
			}
			if got, want := int(binary.LittleEndian.Uint16(buf[4:])), len(buf)-reparseHeaderSize; got != want {
				t.Errorf("reparse data length = %d, want %d", got, want)
			}
			if got := binary.LittleEndian.Uint16(buf[6:]); got != 0 {
				t.Errorf("reserved = %d, want 0", got)
			}
			path := buf[reparseHeaderSize+mountPointFieldsSize:]
			readName := func(offsetField, lengthField int) string {
				offset := int(binary.LittleEndian.Uint16(buf[reparseHeaderSize+offsetField:]))
				length := int(binary.LittleEndian.Uint16(buf[reparseHeaderSize+lengthField:]))
				units := make([]uint16, length/2)
				for i := range units {
					units[i] = binary.LittleEndian.Uint16(path[offset+2*i:])
				}
				if nul := binary.LittleEndian.Uint16(path[offset+length:]); nul != 0 {
					t.Errorf("name at offset %d is not NUL terminated", offset)
				}
				return string(utf16.Decode(units))
			}
			if got := readName(0, 2); got != tc.substitute {
				t.Errorf("substitute name = %q, want %q", got, tc.substitute)
			}
			if got := readName(4, 6); got != tc.target {
				t.Errorf("print name = %q, want %q", got, tc.target)
			}
		})
	}
}

func TestMountPointReparseBufferRejectsBadTargets(t *testing.T) {
	t.Parallel()
	for name, target := range map[string]string{
		"relative":    `dir\target`,
		"rooted":      `\dir\target`,
		"drive only":  `C:dir`,
		"device":      `\\.\pipe\x`,
		"empty":       "",
		"nul":         "C:\\dir\x00x",
		"too long":    `C:\` + strings.Repeat("a", maxReparseDataSize),
		"slash drive": `C:/dir`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if buf, err := mountPointReparseBuffer(target); err == nil {
				t.Fatalf("mountPointReparseBuffer(%q) = %d bytes, want error", target, len(buf))
			}
		})
	}
}
