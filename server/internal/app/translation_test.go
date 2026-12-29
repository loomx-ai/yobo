package app

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The desktop renders service errors using the shared catalog. External errors
// and interpolated values are diagnostics; only application templates belong here.
func TestServiceErrorTranslations(t *testing.T) {
	data, err := os.ReadFile("../../../apps/shared/error-messages.json")
	if err != nil {
		t.Fatal(err)
	}
	var entries []struct{ En, Zh, Tw string }
	if err := json.Unmarshal(data, &entries); err != nil {
		t.Fatal(err)
	}
	translated := map[string]bool{}
	for _, e := range entries {
		translated[e.En] = strings.TrimSpace(e.Zh) != "" && strings.TrimSpace(e.Tw) != ""
	}
	var files []string
	for _, pattern := range []string{
		"*.go", "assistant/*.go", "botconfig/*.go", "connections/*.go", "dingtalkchannel/*.go", "execution/*.go",
		"../httpapi/*.go", "../bots/*.go", "../chat/*.go", "../connectors/*.go", "../connectors/catalog/*.go", "../connectors/hosted/*.go",
		"../dingtalk/*.go", "../linkpreview/*.go", "../loomxaccount/*.go", "../routines/*.go",
		"../settings/*.go", "../work/*.go", "../workspace/*.go",
	} {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, matches...)
	}
	fset := token.NewFileSet()
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		src, err := parser.ParseFile(fset, file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(src, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			switch types.ExprString(call.Fun) {
			case "errors.New", "fmt.Errorf":
				if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
					message, err := strconv.Unquote(lit.Value)
					if err != nil || !translated[message] {
						t.Errorf("%s: missing error translation: %s", fset.Position(lit.Pos()), lit.Value)
					}
				}
			}
			return true
		})
	}
}
