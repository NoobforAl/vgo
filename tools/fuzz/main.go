// Command fuzz runs every fuzz target of the module, one after another, each
// for the same time. It finds the targets itself, so a new FuzzXxx function is
// picked up without a change here.
//
// Run it from the repository root: go run ./tools/fuzz -fuzztime 1m
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type target struct {
	pkg  string // import path
	name string
}

func main() {
	fuzztime := flag.String("fuzztime", "1m", "how long each target runs (go test -fuzztime)")
	match := flag.String("match", "", "run only targets whose \"package.FuzzName\" matches this regular expression")
	list := flag.Bool("list", false, "list the targets and stop")
	flag.Parse()

	if err := run(context.Background(), *fuzztime, *match, *list); err != nil {
		fmt.Fprintln(os.Stderr, "fuzz:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, fuzztime, match string, list bool) error {
	targets, err := findTargets(ctx)
	if err != nil {
		return err
	}
	if match != "" {
		re, err := regexp.Compile(match)
		if err != nil {
			return fmt.Errorf("-match: %w", err)
		}
		kept := targets[:0]
		for _, t := range targets {
			if re.MatchString(t.pkg + "." + t.name) {
				kept = append(kept, t)
			}
		}
		targets = kept
	}
	if len(targets) == 0 {
		return errors.New("no fuzz targets found")
	}
	if list {
		for _, t := range targets {
			fmt.Println(t.pkg, t.name)
		}
		return nil
	}

	var failed []string
	for i, t := range targets {
		fmt.Printf("fuzz: [%d/%d] %s %s for %s\n", i+1, len(targets), t.pkg, t.name, fuzztime)
		start := time.Now()
		cmd := exec.CommandContext(ctx, "go", "test", "-run", "^$",
			"-fuzz", "^"+t.name+"$", "-fuzztime", fuzztime, t.pkg)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			failed = append(failed, t.pkg+" "+t.name)
			fmt.Printf("fuzz: FAIL %s %s after %s\n", t.pkg, t.name, time.Since(start).Round(time.Second))
			continue
		}
		fmt.Printf("fuzz: ok %s %s\n", t.pkg, t.name)
	}
	if len(failed) > 0 {
		return fmt.Errorf("%d of %d targets failed; the inputs are in testdata/fuzz:\n  %s",
			len(failed), len(targets), strings.Join(failed, "\n  "))
	}
	fmt.Printf("fuzz: all %d targets passed\n", len(targets))
	return nil
}

// findTargets reads the test files of every package of the module and returns
// each function "func FuzzXxx(f *testing.F)".
func findTargets(ctx context.Context) ([]target, error) {
	out, err := exec.CommandContext(ctx, "go", "list", "-json", "./...").Output()
	if err != nil {
		return nil, fmt.Errorf("go list: %w", err)
	}

	var targets []target
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var p struct {
			ImportPath   string
			Dir          string
			TestGoFiles  []string
			XTestGoFiles []string
		}
		if err := dec.Decode(&p); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("read go list output: %w", err)
		}
		seen := map[string]bool{}
		for _, file := range append(p.TestGoFiles, p.XTestGoFiles...) {
			names, err := fuzzFuncs(filepath.Join(p.Dir, file))
			if err != nil {
				return nil, err
			}
			for _, n := range names {
				// go test -fuzz needs a name that is unique in the package.
				if !seen[n] {
					seen[n] = true
					targets = append(targets, target{pkg: p.ImportPath, name: n})
				}
			}
		}
	}
	return targets, nil
}

func fuzzFuncs(path string) ([]string, error) {
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	var names []string
	for _, d := range file.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || !strings.HasPrefix(fn.Name.Name, "Fuzz") {
			continue
		}
		params := fn.Type.Params.List
		if len(params) != 1 {
			continue
		}
		star, ok := params[0].Type.(*ast.StarExpr)
		if !ok {
			continue
		}
		if sel, ok := star.X.(*ast.SelectorExpr); ok && sel.Sel.Name == "F" {
			names = append(names, fn.Name.Name)
		}
	}
	return names, nil
}
