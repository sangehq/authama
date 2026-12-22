package timedcmd

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// contextCommands finds each use of os/exec's CommandContext in f, called or
// passed as a value, whatever name the file imports the package under.
func contextCommands(fset *token.FileSet, f *ast.File) (at []string, usesExec bool) {
	name := ""
	for _, im := range f.Imports {
		if p, _ := strconv.Unquote(im.Path.Value); p == "os/exec" {
			name, usesExec = "exec", true
			if im.Name != nil {
				name = im.Name.Name
			}
		}
	}
	if !usesExec {
		return nil, false
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.SelectorExpr:
			if x, ok := v.X.(*ast.Ident); ok && x.Name == name && v.Sel.Name == "CommandContext" {
				at = append(at, fset.Position(v.Pos()).String())
			}
		case *ast.Ident:
			if name == "." && v.Name == "CommandContext" {
				at = append(at, fset.Position(v.Pos()).String())
			}
		}
		return true
	})
	return at, true
}

// Every command with a context is made here, on every system: files are parsed,
// not built, so build-tagged ones count too.
func TestOnlyThisPackageMakesACommandWithAContext(t *testing.T) {
	const self = "../../../internal/util/timedcmd/timedcmd.go"
	files, here := 0, 0
	for _, root := range []string{"../../../internal", "../../../cmd"} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			at, usesExec := contextCommands(fset, f)
			if usesExec {
				files++
			}
			if filepath.ToSlash(path) == self {
				here = len(at)
				return nil
			}
			for _, a := range at {
				t.Errorf("%s: exec.CommandContext: use timedcmd.Command, or a child it leaves can outlast the limit", a)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	// Far fewer files, or no use in this package's own, means the search is broken.
	if files < 20 || here != 1 {
		t.Errorf("read %d files that import os/exec and found %d uses in timedcmd.go; want at least 20, and 1", files, here)
	}
}

// The check itself: it sees a call, a value and other import names, and passes
// a command without a context.
func TestTheGuardSeesEveryForm(t *testing.T) {
	for src, want := range map[string]int{
		`import "os/exec"; var c = exec.CommandContext(ctx, "x")`:               1,
		`import "os/exec"; var f = exec.CommandContext`:                         1,
		`import e "os/exec"; func a() { _ = e.CommandContext(ctx, "x").Run() }`: 1,
		`import . "os/exec"; var c = CommandContext(ctx, "x")`:                  1,
		`import "os/exec"; var c = exec.Command("x")`:                           0,
	} {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, "p.go", "package p; "+src, 0)
		if err != nil {
			t.Fatal(err)
		}
		if at, _ := contextCommands(fset, f); len(at) != want {
			t.Errorf("%s: found %d, want %d", src, len(at), want)
		}
	}
}
