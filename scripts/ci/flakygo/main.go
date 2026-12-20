// SPDX-License-Identifier: Apache-2.0

// Command flakygo lists runnable top-level tests in the changed files by package.
package main

import (
	"encoding/json"
	"go/ast"
	"go/build"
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
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || !testName.MatchString(fn.Name.Name) {
				continue
			}
			if isEntryPoint(fn) {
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
