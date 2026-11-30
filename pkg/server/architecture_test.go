package server

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The upper layer must not reach a concrete adapter. All agent operations go
// through pkg/agent.Supervisor/Executor; this test is the compile-time guard.
func TestServerProductionDoesNotImportAdapters(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		for _, spec := range f.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				continue
			}
			if path == "github.com/esrrhs/divvy/pkg/backends" || strings.HasPrefix(path, "github.com/esrrhs/divvy/pkg/backends/") {
				t.Fatalf("%s imports concrete adapter %q; use pkg/agent instead", file, path)
			}
		}
	}
}
