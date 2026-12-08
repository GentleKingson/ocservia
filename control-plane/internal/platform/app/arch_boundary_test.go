package app

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestArchitectureImportBoundaries enforces the compile-time dependency rules
// documented in docs/architecture.md:
//   - Domain and HTTP packages never import assembly (internal/platform/app).
//   - Business packages use PostgreSQL stores and pgx isolation constants only.
//   - No Go package imports Iroh.
func TestArchitectureImportBoundaries(t *testing.T) {
	moduleRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "list", "-json", "./...")
	cmd.Dir = moduleRoot
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list -json ./...: %v", err)
	}

	const modulePrefix = "github.com/GentleKingson/ocservia/control-plane/"
	const appPkg = modulePrefix + "internal/platform/app"

	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var pkg struct {
			ImportPath string   `json:"ImportPath"`
			Imports    []string `json:"Imports"`
			Dir        string   `json:"Dir"`
			GoFiles    []string `json:"GoFiles"`
		}
		if err := dec.Decode(&pkg); err == io.EOF {
			break
		} else if err != nil {
			t.Fatalf("decode go list output: %v", err)
		}
		rel := strings.TrimPrefix(pkg.ImportPath, modulePrefix)
		for _, imp := range pkg.Imports {
			if strings.Contains(strings.ToLower(imp), "/iroh") || strings.HasSuffix(strings.ToLower(imp), "iroh") {
				t.Errorf("%s must not import Iroh (%s)", rel, imp)
			}
			if imp == appPkg && !strings.HasPrefix(rel, "cmd/") && rel != "internal/platform/app" {
				t.Errorf("%s must not import assembly package %s", rel, appPkg)
			}
			isDriverImport := strings.HasPrefix(imp, "github.com/jackc/pgx/")
			allowedDriverConsumer := strings.HasPrefix(rel, "cmd/") ||
				rel == "internal/platform/app" ||
				rel == "internal/database/postgres" ||
				rel == "internal/database/connection" ||
				rel == "migrations" ||
				rel == "internal/testfixture"
			if isDriverImport && !allowedDriverConsumer {
				if imp != "github.com/jackc/pgx/v5" {
					t.Errorf("%s must stay decoupled from SQL driver package %s", rel, imp)
				} else {
					assertIsolationOnly(t, pkg.Dir, pkg.GoFiles)
				}
			}
			if imp == modulePrefix+"internal/database/connection" && !allowedDriverConsumer && rel != "internal/platform/config" {
				t.Errorf("%s must not import %s", rel, imp)
			}
		}
	}
}

func assertIsolationOnly(t *testing.T, dir string, files []string) {
	t.Helper()
	set := token.NewFileSet()
	for _, name := range files {
		file, err := parser.ParseFile(set, filepath.Join(dir, name), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range file.Imports {
			if imp.Path.Value == `"github.com/jackc/pgx/v5"` && imp.Name != nil {
				t.Errorf("%s: pgx must not be aliased", set.Position(imp.Pos()))
			}
		}
		ast.Inspect(file, func(node ast.Node) bool {
			if sel, ok := node.(*ast.SelectorExpr); ok {
				if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "pgx" {
					switch sel.Sel.Name {
					case "ReadCommitted", "RepeatableRead", "Serializable":
					default:
						t.Errorf("%s: domains may select isolation levels, not use pgx.%s", set.Position(sel.Pos()), sel.Sel.Name)
					}
				}
			}
			return true
		})
	}
}
