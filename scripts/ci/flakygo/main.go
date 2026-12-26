// SPDX-License-Identifier: Apache-2.0

// Command flakygo lists runnable top-level tests in the changed files by package.
package main

import (
	"encoding/json"
	"go/ast"
	"go/build"
	"go/doc"
	"go/parser"
	"go/token"
	"log"
	"os"
	"path/filepath"
	"regexp"
)

var testName = regexp.MustCompile(`^(Test|Fuzz|Example)([^\p{Ll}]|$)`)

// Go also accepts TestMain(*testing.T) as an ordinary test. Only the
// package entry point takes *testing.M.
func isEntryPoint(fn *ast.FuncDecl) bool {
	if fn.Name.Name != "TestMain" || len(fn.Type.Params.List) != 1 {
		return false
	}
	ptr, ok := fn.Type.Params.List[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	switch typ := ptr.X.(type) {
	case *ast.SelectorExpr:
		return typ.Sel.Name == "M"
	case *ast.Ident:
		return typ.Name == "M"
	}
	return false
}

// silentExamples lists the examples of the file that `go test` compiles but
// does not run, because they have no output comment. It applies the same
// go/doc rule as `go test`, where an empty output comment still runs.
func silentExamples(file *ast.File) map[string]bool {
	silent := make(map[string]bool)
	for _, example := range doc.Examples(file) {
		if example.Output == "" && !example.EmptyOutput {
			silent["Example"+example.Name] = true
		}
	}
	return silent
}

func collect(paths []string) (map[string][]string, error) {
	tests := make(map[string][]string)
	for _, path := range paths {
		dir := filepath.Dir(path)
		match, err := build.Default.MatchFile(dir, filepath.Base(path))
		if err != nil {
			return nil, err
		}
		if !match {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		silent := silentExamples(file)
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || !testName.MatchString(fn.Name.Name) {
				continue
			}
			if isEntryPoint(fn) || silent[fn.Name.Name] {
				continue
			}
			tests[dir] = append(tests[dir], fn.Name.Name)
		}
	}
	return tests, nil
}

func main() {
	tests, err := collect(os.Args[1:])
	if err != nil {
		log.Fatal(err)
	}
	if err := json.NewEncoder(os.Stdout).Encode(tests); err != nil {
		log.Fatal(err)
	}
}
