// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestCollect(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(name, source string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	files := []string{
		write("one_test.go", `package example
// func TestFake(t *testing.T) {}
func TestMain(m *testing.M) {}
func TestOne(t *testing.T) {}
func Testhelper() {}
func (s Suite) TestMethod() {}
func FuzzDecoder(f *testing.F) {}
`),
		write("two_test.go", "package example_test\nfunc TestTwo(t *testing.T) {}\nfunc TestMain(t *testing.T) {}\n"),
		write("other_test.go", "//go:build ignore\n\npackage example\nfunc TestIgnored(t *testing.T) {}\n"),
	}
	got, err := collect(files)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{dir: {"TestOne", "FuzzDecoder", "TestTwo", "TestMain"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if _, err := collect([]string{write("broken_test.go", "package")}); err == nil {
		t.Fatal("accepted invalid Go source")
	}
}
