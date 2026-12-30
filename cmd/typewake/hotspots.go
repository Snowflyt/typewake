package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/microsoft/TypeScript/tsc/internal/ast"
	"github.com/microsoft/TypeScript/tsc/internal/checker"
	"github.com/microsoft/TypeScript/tsc/internal/compiler"
	"github.com/microsoft/TypeScript/tsc/internal/core"
	"github.com/microsoft/TypeScript/tsc/internal/execute/tsc"
	"github.com/microsoft/TypeScript/tsc/internal/scanner"
)

func runTypewakeHotspots(args []string) int {
	flags := flag.NewFlagSet("hotspots", flag.ContinueOnError)
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "Usage: typewake hotspots [--project tsconfig.json]")
		fmt.Fprintln(flags.Output(), "Ranks source spans by instantiations in one cold semantic check. Overrides noCheck and writes no build state.")
	}
	project := flags.String("project", "tsconfig.json", "path to tsconfig.json")
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 {
		return typewakeUsageError("expected --project <tsconfig>")
	}
	sys := newSystem()
	cache := &tsc.ExtendedConfigCache{}
	config, err := typewakeConfig(sys, cache, "", *project)
	if err != nil {
		return typewakeUsageError(err.Error())
	}
	options := config.CompilerOptions()
	options.NoEmit = core.TSTrue
	options.NoCheck = core.TSFalse
	options.SingleThreaded = core.TSTrue
	host := compiler.NewCachedFSCompilerHost(sys.FS(), sys.DefaultLibraryPath(), cache, nil, nil)
	ctx := context.Background()
	// NewProgram only fails when its context is cancelled.
	program, _ := compiler.NewProgram(ctx, compiler.ProgramOptions{Config: config, Host: host})
	var owned uint64
	var rows []checker.TypewakeHotspot
	messages := compiler.GetDiagnosticsOfAnyProgram(ctx, program, nil, false, program.GetBindDiagnostics,
		func(ctx context.Context, file *ast.SourceFile) (diagnostics []*ast.Diagnostic) {
			c, done := program.GetTypeChecker(ctx)
			defer done()
			owned, rows = c.TypewakeHotspots(func() { diagnostics = program.GetSemanticDiagnostics(ctx, file) })
			return diagnostics
		})
	if !options.ListFilesOnly.IsTrue() {
		if result := program.Emit(ctx, compiler.EmitOptions{}); result != nil {
			messages = append(messages, result.Diagnostics...)
		}
	}
	total := uint64(program.InstantiationCount())
	if owned > total {
		return typewakeUsageError("scoped instantiations exceeded project count")
	}
	diagnostics := compiler.SortAndDeduplicateDiagnostics(messages)
	report := tsc.CreateDiagnosticReporter(sys, os.Stderr, config.Locale(), &core.CompilerOptions{Pretty: core.TSFalse})
	for _, d := range diagnostics {
		report(d)
	}
	fmt.Printf("Type instantiations: %d total, %d outside measured scopes\n", total, total-owned)
	fmt.Println("Cold check. Compare project totals to measure savings.")
	for _, row := range rows {
		file := row.File
		if !strings.HasPrefix(file, "bundled:///") {
			if rel, err := filepath.Rel(string(sys.GetCurrentDirectory()), file); err == nil {
				file = filepath.ToSlash(rel)
			}
		}
		fmt.Printf("%s:%d:%d  %s %s  self %d (%.1f%%)  total %d\n", file, row.Line, row.Column, row.Kind, row.Text, row.Self, 100*float64(row.Self)/float64(total), row.Inclusive)
		if ast.IsCallExpression(row.Node) || ast.IsNewExpression(row.Node) {
			source := ast.GetSourceFileOfNode(row.Node)
			start := scanner.GetTokenPosOfNode(row.Node, source, false)
			if typewakeCallAt(source, start) != row.Node {
				at := row.Node.End() - 1
				if typewakeCallAt(source, at) == row.Node {
					line, col := scanner.GetECMALineAndUTF16CharacterOfPosition(source, at)
					fmt.Printf("  call at %s:%d:%d\n", file, line+1, col+1)
				}
			}
		}
	}
	if len(diagnostics) > 0 {
		return 1
	}
	return 0
}
