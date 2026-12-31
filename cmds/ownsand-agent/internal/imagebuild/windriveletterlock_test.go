// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

func TestWindowsDriveLetterLockDoesNotCallMutexAPI(t *testing.T) {
	t.Parallel()
	// The runtime fixture uses a private test name. Check the production path
	// separately so restoring the old mutex call also fails the regression test.
	files := []string{"windows_windows.go", "windisk_windows.go", "windriveletterlock_windows.go", "winisolock_windows.go"}
	positions := token.NewFileSet()
	for _, name := range files {
		file, err := parser.ParseFile(positions, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			selector, ok := node.(*ast.SelectorExpr)
			if ok {
				switch selector.Sel.Name {
				case "CreateMutex", "CreateMutexEx", "OpenMutex":
					t.Errorf("%s uses the Windows mutex API for image build locking", positions.Position(selector.Pos()))
				}
			}
			return true
		})
	}
}
