package main

import (
	"bufio"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"flag"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/astnav"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/internal/compiler"
	"github.com/microsoft/typescript-go/internal/core"
	"github.com/microsoft/typescript-go/internal/execute/tsc"
	"github.com/microsoft/typescript-go/internal/locale"
	"github.com/microsoft/typescript-go/internal/scanner"
	"github.com/microsoft/typescript-go/internal/tsoptions"
	"github.com/microsoft/typescript-go/internal/tspath"
)

var typewakeVersion = "dev"
var typewakeCompilerVersion = "unknown"

func printTypewakeHelp() {
	fmt.Print(`typewake explains TypeScript checker decisions at a source location.

Usage:
  typewake flow FILE:LINE:COLUMN       Why does this variable have this type?
  typewake call FILE:LINE:COLUMN       Explain a call or follow a TS7023 location.
  typewake relation FILE:LINE         Why didn't this type match a union member?
  typewake relation FILE --cost      Which type comparisons instantiated the most types?
  typewake trace FILE:LINE:COLUMN     How did this conditional type evaluate?
  typewake trace FILE:LINE:COLUMN --check  Compare the project error with the isolated type
  typewake tsc [options]              Run the bundled TypeScript compiler
  typewake --version

For example: typewake call src/index.ts:42:18
Add --json for structured output. Run a command with --help for details.
`)
}

func runTypewakeTrace(args []string, command string) int {
	var project, aliases, find string
	var whyID uint64
	var outputJSON, interactive, check, relationCost bool
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	locationSpec := "FILE:LINE:COLUMN"
	if command == "relation" {
		locationSpec = "FILE:LINE"
	}
	flags.Usage = func() {
		out := flags.Output()
		fmt.Fprintf(out, "Usage: typewake %s %s [options]\n\n", command, locationSpec)
		switch command {
		case "flow":
			fmt.Fprintln(out, "Point at the variable being read. In value.name select value; in value = value select the right side.")
			fmt.Fprintln(out, "Loop steps follow the checker’s order, showing both the loop header and the read that used its type.")
			fmt.Fprintln(out, "Example: typewake flow src/index.ts:42:18")
		case "call":
			fmt.Fprintln(out, "Point inside the call, on the callee or an argument.")
			fmt.Fprintln(out, "For TS7023, use the function-name location from the diagnostic to follow a recorded recursive call.")
			fmt.Fprintln(out, "Shows inferred types and what the call returns, even if the error is outside it.")
			fmt.Fprintln(out, "Example: typewake call src/index.ts:42:18")
		case "relation":
			fmt.Fprintln(out, "Use the line of the failing assignment or argument. Shows tested union members and reused comparisons.")
			fmt.Fprintln(out, "A diagnostic location with a column also works; the check still covers the whole line.")
			fmt.Fprintln(out, "Example: typewake relation src/index.ts:42")
			fmt.Fprintln(out, "To find expensive type comparisons, use typewake relation src/index.ts --cost.")
		case "trace":
			fmt.Fprintln(out, "Point at a type reference, or pass a compiler diagnostic location with --check.")
			fmt.Fprintln(out, "Example: typewake trace src/index.ts:42:18")
		}
		if command != "relation" {
			fmt.Fprintln(out, "Line and column start at 1; columns count UTF-16 code units.")
		}
		fmt.Fprintln(out, "\n  --project PATH  Use this tsconfig.json or project directory (default: nearest tsconfig.json).")
		fmt.Fprintln(out, "  --json          Print structured output.")
		if command == "relation" {
			fmt.Fprintln(out, "  --cost          Use FILE instead of FILE:LINE. Rank compatibility and inferred type argument checks by instantiations.")
		}
		if command == "trace" {
			fmt.Fprintln(out, "  --check         Show project diagnostics beside the isolated type result.")
			fmt.Fprintln(out, "  --match ALIASES Show named aliases (example: Parse,Inner:42).")
			fmt.Fprintln(out, "  --find TYPE     Show steps that display this exact type.")
			fmt.Fprintln(out, "  --why STEP      Inspect a recorded step by its printed step number.")
			fmt.Fprintln(out, "  --interactive   Browse the trace at a prompt.")
		}
	}
	flags.StringVar(&project, "project", "", "path to a tsconfig.json")
	flags.BoolVar(&outputJSON, "json", false, "emit JSON")
	if command == "relation" {
		flags.BoolVar(&relationCost, "cost", false, "rank compatibility and inferred type argument checks by instantiations")
	}
	if command == "trace" {
		flags.BoolVar(&check, "check", false, "show project diagnostics beside the isolated type result")
		flags.StringVar(&aliases, "match", "", "aliases to show, optionally followed by a source line")
		flags.StringVar(&find, "find", "", "show checks with this exact displayed type")
		flags.Func("why", "explain a recorded step by number", func(value string) error {
			step, err := strconv.ParseUint(value, 10, 64)
			if err != nil || step == 0 {
				return fmt.Errorf("expected a positive step number")
			}
			whyID = step
			return nil
		})
		flags.BoolVar(&interactive, "interactive", false, "step through the captured trace at a command prompt")
	}
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		flags.SetOutput(os.Stdout)
		flags.Usage()
		return 0
	}
	if len(args) != 0 && !strings.HasPrefix(args[0], "-") {
		args = append(slices.Clone(args[1:]), args[0])
	}
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if flags.NArg() != 1 {
		flags.Usage()
		return typewakeUsageError("expected one " + locationSpec)
	}
	modes := 0
	for _, selected := range []bool{aliases != "", find != "", outputJSON && whyID == 0, interactive, whyID != 0} {
		if selected {
			modes++
		}
	}
	if modes > 1 {
		return typewakeUsageError("choose one of --match, --find, --json, --interactive, or --why (with optional --json)")
	}
	if check && (aliases != "" || find != "" || whyID != 0 || interactive) {
		return typewakeUsageError("--check takes only --project and --json")
	}

	fileName := flags.Arg(0)
	var line, col uint64
	if !relationCost {
		// Split from the right so a Windows drive letter stays part of the path.
		location, last, ok := strings.CutLast(flags.Arg(0), ":")
		lineText, colText := last, "1"
		fileName = location
		beforeColumn, middle, found := strings.CutLast(location, ":")
		_, middleErr := strconv.ParseUint(middle, 10, 31)
		if command != "relation" || found && middleErr == nil {
			fileName, lineText, colText = beforeColumn, middle, last
			ok = ok && found
		}
		var lineErr, colErr error
		line, lineErr = strconv.ParseUint(lineText, 10, 31)
		col, colErr = strconv.ParseUint(colText, 10, 31)
		if !ok || fileName == "" || lineErr != nil || colErr != nil || line == 0 || col == 0 {
			return typewakeUsageError("expected " + locationSpec + " with positive numbers")
		}
	}

	sys := newSystem()
	inputFileName := fileName
	fileName = tspath.GetNormalizedAbsolutePath(fileName, sys.GetCurrentDirectory())
	cache := &tsc.ExtendedConfigCache{}
	config, err := typewakeConfig(sys, cache, fileName, project)
	if err != nil {
		return typewakeUsageError(err.Error())
	}

	host := compiler.NewCachedFSCompilerHost(sys.GetCurrentDirectory(), sys.FS(), sys.DefaultLibraryPath(), cache, nil)
	program := compiler.NewProgram(compiler.ProgramOptions{Config: config, Host: host})
	file := program.GetSourceFile(fileName)
	if file == nil {
		return typewakeUsageError("file is not part of the TypeScript project: " + fileName)
	}

	if relationCost {
		c, release := program.GetTypeCheckerForFileExclusive(context.Background(), file)
		defer release()
		return printTypewakeRelationCosts(c, file, outputJSON)
	}
	l := int(line) - 1
	if l >= len(file.ECMALineMap()) {
		return typewakeUsageError("line is outside the file")
	}
	if command == "relation" {
		c, release := program.GetTypeCheckerForFileExclusive(context.Background(), file)
		defer release()
		return printTypewakeRelations(c, file, l, outputJSON)
	}
	position := scanner.ComputePositionOfLineAndUTF16Character(file.ECMALineMap(), l, core.UTF16Offset(col-1), file.Text(), true)
	actualLine, actualColumn := scanner.GetECMALineAndUTF16CharacterOfPosition(file, position)
	if actualLine != l || actualColumn != core.UTF16Offset(col-1) {
		return typewakeUsageError("column is outside the line or splits a UTF-16 surrogate pair")
	}
	node := astnav.GetTouchingToken(file, position)
	if command == "flow" {
		if node == nil || !ast.IsIdentifier(node) || position < scanner.GetTokenPosOfNode(node, file, false) || position >= node.End() {
			return typewakeUsageError("no identifier at that position")
		}
		if node.Parent != nil && ast.IsPropertyAccessExpression(node.Parent) && node.Parent.Name() == node {
			receiver := node.Parent.AsPropertyAccessExpression().Expression
			if ast.IsIdentifier(receiver) {
				receiverLine, receiverColumn := scanner.GetECMALineAndUTF16CharacterOfPosition(file, scanner.GetTokenPosOfNode(receiver, file, false))
				return typewakeUsageError(fmt.Sprintf("point at the receiver %q at %d:%d", receiver.Text(), receiverLine+1, receiverColumn+1))
			}
			return typewakeUsageError("flow expects a variable reference, not a property name")
		}
		c, release := program.GetTypeCheckerForFileExclusive(context.Background(), file)
		defer release()
		return printTypewakeFlow(c, file, node, outputJSON)
	}
	if command == "call" {
		if node != nil && node.Parent != nil && ast.IsFunctionLike(node.Parent) &&
			ast.GetNameOfDeclaration(node.Parent) == node &&
			position >= scanner.GetTokenPosOfNode(node, file, false) && position < node.End() {
			node = node.Parent
		} else {
			for node != nil && !ast.IsCallExpression(node) && !ast.IsNewExpression(node) {
				node = node.Parent
			}
			if node == nil || position < scanner.GetTokenPosOfNode(node, file, false) || position >= node.End() {
				return typewakeUsageError("no call at that position; point at the callee, an argument, or the TS7023 diagnostic location")
			}
		}
		c, release := program.GetTypeCheckerForFileExclusive(context.Background(), file)
		defer release()
		return printTypewakeCall(c, file, node, inputFileName, outputJSON)
	}
	ref := ast.FindAncestorKind(node, ast.KindTypeReference)
	if ref != nil && (position < scanner.GetTokenPosOfNode(ref, file, false) || position >= ref.End()) {
		ref = nil
	}
	if check {
		// Do not warm project-order caches with a single-reference type query.
		checked := compiler.NewProgram(compiler.ProgramOptions{Config: config, Host: host})
		start := position
		if ref != nil {
			node = ref
			start = scanner.GetTokenPosOfNode(ref, file, false)
		}
		report := typewakeCheckLocation(checked, checked.GetSourceFile(fileName), position, ref)
		result := ""
		var enclosing *typewakeIsolatedType
		if node != nil && (ast.IsExpression(node) || ast.IsTypeNode(node)) {
			c, release := program.GetTypeCheckerForFileExclusive(context.Background(), file)
			defer release()
			if t := c.TypewakeTypeAtLocation(node); t != nil {
				result = c.TypeToString(t)
				if expanded := typewakeUnionMembers(c, t, result); expanded != "" {
					result = expanded
				}
			}
			if ref != nil && ref.Parent != nil && ref.Parent.Kind == ast.KindTypeReference &&
				slices.ContainsFunc(report.diagnostics, func(d typewakeCheckedDiagnostic) bool { return d.Code == 2344 }) {
				if t := c.TypewakeTypeAtLocation(ref.Parent); t != nil {
					enclosing = &typewakeIsolatedType{
						Reference: scanner.GetTextOfNode(ref.Parent.AsTypeReferenceNode().TypeName),
						Result:    c.TypeToStringEx(t, nil, checker.TypeFormatFlagsInTypeAlias, nil),
					}
				}
			}
		}
		line, col := scanner.GetECMALineAndUTF16CharacterOfPosition(file, start)
		return printTypewakeCheckedTrace(file.FileName(), line+1, int(col)+1, report, result, enclosing, outputJSON)
	}
	if ref == nil {
		return typewakeUsageError("no type reference at that position")
	}
	node = ref

	c, release := program.GetTypeCheckerForFileExclusive(context.Background(), file)
	defer release()
	t, events, omitted, why := c.TypewakeTraceAtLocation(node, interactive || whyID != 0, whyID)
	if t == nil {
		fmt.Fprintln(os.Stderr, "typewake: checker could not resolve the selected type reference")
		return 1
	}
	// Printing can resolve lazy members. Do it only after trace capture has ended.
	result := c.TypeToString(t)
	if whyID != 0 {
		for _, event := range events {
			if event.Step == whyID && (event.Kind == "true" || event.Kind == "false" || event.Kind == "deferred" || event.Kind == "intersection-never") {
				return printTypewakeWhy(event, why, outputJSON)
			}
		}
		return typewakeUsageError("no recorded decision at step " + strconv.FormatUint(whyID, 10))
	}
	source := scanner.GetTextOfNode(node)
	expandedUnion := typewakeUnionMembers(c, t, result)
	if outputJSON {
		startLine, startCol := scanner.GetECMALineAndUTF16CharacterOfPosition(file, scanner.GetTokenPosOfNode(node, file, false))
		out := struct {
			SchemaVersion     int                     `json:"schemaVersion"`
			TypewakeVersion   string                  `json:"typewakeVersion"`
			TypeScriptVersion string                  `json:"typescriptVersion"`
			File              string                  `json:"file"`
			Line              int                     `json:"line"`
			Column            int                     `json:"column"`
			Source            string                  `json:"source"`
			Result            string                  `json:"result"`
			ResultShape       string                  `json:"resultShape,omitempty"`
			ExpandedResult    string                  `json:"expandedResult,omitempty"`
			Events            []checker.TypewakeEvent `json:"events"`
			Omitted           int                     `json:"omitted"`
		}{
			SchemaVersion: 1, TypewakeVersion: typewakeVersion, TypeScriptVersion: typewakeCompilerVersion,
			File: file.FileName(), Line: startLine + 1, Column: int(startCol) + 1,
			Source: source, Result: result, ExpandedResult: expandedUnion, Events: events, Omitted: omitted,
		}
		if t.Flags()&checker.TypeFlagsObject != 0 {
			switch {
			case t.IsTupleType():
				out.ResultShape = "tuple"
			case c.IsArrayType(t):
				out.ResultShape = "array"
			default:
				out.ResultShape = "object"
			}
			if t.Alias() != nil {
				flags := checker.TypeFormatFlagsAllowUniqueESSymbolType | checker.TypeFormatFlagsUseAliasDefinedOutsideCurrentScope
				expanded := c.TypeToStringEx(t, nil, flags, &checker.VerbosityContext{Level: 1, MaxTruncationLength: 160})
				if expanded != result {
					out.ExpandedResult = expanded
				}
			}
		}
		encoder := jsontext.NewEncoder(os.Stdout, jsontext.EscapeForJS(true), jsontext.AllowInvalidUTF8(true))
		if err := json.MarshalEncode(encoder, out, json.Deterministic(true)); err != nil {
			return typewakeUsageError(err.Error())
		}
		return 0
	}

	fmt.Printf("%s → %s\n", source, result)
	if expandedUnion != "" {
		fmt.Printf("  %s\n", expandedUnion)
	}
	if interactive {
		return replayTypewakeTrace(events, omitted, why)
	}
	printTypewakeEvents(c, events, aliases, find, omitted)
	return 0
}

type typewakeLimit struct {
	Code              int32                              `json:"code"`
	Line              int                                `json:"line"`
	Column            int                                `json:"column"`
	Guard             string                             `json:"guard,omitempty"`
	Value             uint32                             `json:"value,omitzero"`
	Branches          []typewakeLimitBranch              `json:"branches,omitempty"`
	InstantiationPath *checker.TypewakeInstantiationPath `json:"instantiationPath,omitempty"`
	OmittedBranches   int                                `json:"omittedBranches,omitzero"`
}

type typewakeLimitBranch struct {
	File   string `json:"file"`
	Line   int    `json:"line"`
	Column int    `json:"column"`
	Source string `json:"source"`
}

type typewakeProjectCheck struct {
	limits      []typewakeLimit
	diagnostics []typewakeCheckedDiagnostic
}

type typewakeCheckedDiagnostic struct {
	typewakeDiagnostic
	Source string `json:"source,omitempty"`
}

func typewakeCheckLocation(program *compiler.Program, file *ast.SourceFile, position int, ref *ast.Node) typewakeProjectCheck {
	type span struct{ start, end int }
	type hit struct {
		span
		guard string
	}
	type observation struct {
		value    uint32
		branches []*ast.Node
		omitted  int
		path     *checker.TypewakeInstantiationPath
	}
	observed := make(map[hit]observation)
	// A variable assignment can report on the binding rather than its annotation.
	// Match only that name, never the whole declaration, initializer, or source line.
	var name *ast.Node
	if ref != nil && ref.Parent != nil && ast.IsVariableDeclaration(ref.Parent) && ref.Parent.Type() == ref {
		name = ref.Parent.Name()
	}
	matches := func(d *ast.Diagnostic) bool {
		if d.File() != file {
			return false
		}
		if d.Pos() == position || d.Pos() < position && position < d.End() {
			return true
		}
		if ref != nil && scanner.GetTokenPosOfNode(ref, file, false) <= d.Pos() && d.End() <= ref.End() {
			return true
		}
		return name != nil && scanner.GetTokenPosOfNode(name, file, false) == d.Pos() && name.End() == d.End()
	}
	var mu sync.Mutex
	program.ForEachCheckerParallel(func(_ int, c *checker.Checker) {
		c.TypewakeLimit = func(d *ast.Diagnostic, guard string, value uint32, branches []*ast.Node, path func() checker.TypewakeInstantiationPath) {
			if !matches(d) {
				return
			}
			mu.Lock()
			key := hit{span{d.Pos(), d.End()}, guard}
			if _, exists := observed[key]; !exists {
				const maxBranches = 6
				event := observation{value: value}
				if path != nil {
					result := path()
					event.path = &result
				}
				var previous *ast.Node
				for _, branch := range branches {
					if previous == branch {
						continue
					}
					previous = branch
					if len(event.branches) == maxBranches {
						event.omitted++
						continue
					}
					event.branches = append(event.branches, branch)
				}
				observed[key] = event
			}
			mu.Unlock()
		}
	})

	report := typewakeProjectCheck{limits: []typewakeLimit{}}
	for _, d := range program.GetSemanticDiagnostics(context.Background(), nil) {
		if !matches(d) {
			continue
		}
		line, col := scanner.GetECMALineAndUTF16CharacterOfPosition(file, d.Pos())
		// A speculative or directive-suppressed guard is not an emitted diagnostic.
		if d.Code() == 2589 {
			before := len(report.limits)
			for _, guard := range []string{"instantiationDepth", "instantiationCount", "tailIterations"} {
				if event, ok := observed[hit{span{d.Pos(), d.End()}, guard}]; ok {
					limit := typewakeLimit{
						Code: d.Code(), Line: line + 1, Column: int(col) + 1, Guard: guard,
						Value: event.value, OmittedBranches: event.omitted, InstantiationPath: event.path,
					}
					for _, branch := range event.branches {
						sourceFile := ast.GetSourceFileOfNode(branch)
						if sourceFile == nil {
							continue
						}
						pos := scanner.GetTokenPosOfNode(branch, sourceFile, false)
						line, col := scanner.GetECMALineAndUTF16CharacterOfPosition(sourceFile, pos)
						source := scanner.GetTextOfNode(branch)
						runes := []rune(source)
						if len(runes) > 160 {
							source = string(runes[:160]) + "…"
						}
						limit.Branches = append(limit.Branches, typewakeLimitBranch{sourceFile.FileName(), line + 1, int(col) + 1, source})
					}
					report.limits = append(report.limits, limit)
				}
			}
			if len(report.limits) == before {
				report.limits = append(report.limits, typewakeLimit{Code: d.Code(), Line: line + 1, Column: int(col) + 1})
			}
			continue
		}
		source := ""
		if d.Code() == 2344 && 0 <= d.Pos() && d.Pos() < d.End() && d.End() <= len(file.Text()) && d.End()-d.Pos() <= 160 {
			argument := file.Text()[d.Pos():d.End()]
			if !strings.ContainsAny(argument, "\r\n") {
				source = argument
			}
		}
		report.diagnostics = append(report.diagnostics, typewakeCheckedDiagnostic{
			typewakeDiagnostic: typewakeDiagnostic{
				Code: d.Code(), Line: line + 1, Column: int(col) + 1,
				Message: d.Localize(locale.Default), Details: typewakeDiagnostics(d.MessageChain()),
			},
			Source: source,
		})
	}
	return report
}

func typewakeUnionMembers(c *checker.Checker, t *checker.Type, name string) string {
	if t.Flags()&checker.TypeFlagsUnion == 0 || t.Alias() == nil {
		return ""
	}
	members := c.TypeToStringEx(t, nil, checker.TypeFormatFlagsInTypeAlias, nil)
	if members == name {
		return ""
	}
	return members
}

type typewakeIsolatedType struct {
	Reference string `json:"reference"`
	Result    string `json:"result"`
}

func printTypewakeCheckedTrace(file string, line, column int, report typewakeProjectCheck, result string, enclosing *typewakeIsolatedType, outputJSON bool) int {
	if outputJSON {
		out := struct {
			SchemaVersion      int                         `json:"schemaVersion"`
			TypewakeVersion    string                      `json:"typewakeVersion"`
			TypeScriptVersion  string                      `json:"typescriptVersion"`
			File               string                      `json:"file"`
			Line               int                         `json:"line"`
			Column             int                         `json:"column"`
			CheckedLimits      []typewakeLimit             `json:"checkedLimits"`
			CheckedDiagnostics []typewakeCheckedDiagnostic `json:"checkedDiagnostics,omitempty"`
			IsolatedResult     string                      `json:"isolatedResult,omitempty"`
			EnclosingIsolated  *typewakeIsolatedType       `json:"enclosingIsolated,omitempty"`
		}{1, typewakeVersion, typewakeCompilerVersion, file, line, column, report.limits, report.diagnostics, result, enclosing}
		encoder := jsontext.NewEncoder(os.Stdout, jsontext.EscapeForJS(true), jsontext.AllowInvalidUTF8(true))
		if err := json.MarshalEncode(encoder, out, json.Deterministic(true)); err != nil {
			return typewakeUsageError(err.Error())
		}
		return 0
	}

	if len(report.limits) == 0 && len(report.diagnostics) == 0 {
		fmt.Println("No project diagnostics at the selected location.")
	}
	for _, limit := range report.limits {
		switch limit.Guard {
		case "instantiationDepth":
			fmt.Printf("%s:%d:%d: TS2589: reached a depth of %d nested type instantiations\n", file, limit.Line, limit.Column, limit.Value)
		case "instantiationCount":
			fmt.Printf("%s:%d:%d: TS2589: reached the local budget of %d type instantiations\n", file, limit.Line, limit.Column, limit.Value)
		case "tailIterations":
			fmt.Printf("%s:%d:%d: TS2589: reached %d tail iterations in a conditional type\n", file, limit.Line, limit.Column, limit.Value)
		default:
			fmt.Printf("%s:%d:%d: TS2589: checker limit was not recorded\n", file, limit.Line, limit.Column)
		}
		if limit.InstantiationPath != nil {
			printTypewakeInstantiationPath(*limit.InstantiationPath)
		}
		if len(limit.Branches) != 0 {
			fmt.Println("  Active conditional branches (outermost first):")
		}
		for _, branch := range limit.Branches {
			fmt.Printf("    %s:%d:%d  %s\n", branch.File, branch.Line, branch.Column, branch.Source)
		}
		if limit.OmittedBranches != 0 {
			fmt.Printf("    … %d more branches\n", limit.OmittedBranches)
		}
	}
	for _, d := range report.diagnostics {
		if d.Source != "" && len(d.Details) == 1 {
			reason := d.Details[0]
			for len(reason.Details) == 1 {
				reason = reason.Details[0]
			}
			if len(reason.Details) == 0 {
				fmt.Printf("TS%d at %d:%d: Type argument %s fails its constraint.\n", d.Code, d.Line, d.Column, d.Source)
				fmt.Println("  " + reason.Message)
				continue
			}
		}
		fmt.Printf("TS%d at %d:%d: %s\n", d.Code, d.Line, d.Column, d.Message)
		printTypewakeDiagnostics(d.Details, "  ")
	}
	if result == "" {
		result = "(unresolved)"
	}
	fmt.Printf("Isolated result: %s\n", result)
	if enclosing != nil {
		fmt.Printf("Enclosing %s in isolation: %s\n", enclosing.Reference, enclosing.Result)
	}
	return 0
}

func printTypewakeInstantiationPath(path checker.TypewakeInstantiationPath) {
	site := func(frame checker.TypewakeInstantiationSite) string {
		if frame.File == "" {
			return frame.Type
		}
		return fmt.Sprintf("%s (%s:%d:%d)", frame.Type, frame.File, frame.Line, frame.Column)
	}
	printGroups := func(groups []checker.TypewakeInstantiationGroup) {
		for _, group := range groups {
			parts := make([]string, 0, len(group.Frames))
			for _, frame := range group.Frames {
				parts = append(parts, site(frame))
			}
			label := strings.Join(parts, " → ")
			if group.Repeat > 1 {
				fmt.Printf("    [%s] ×%d\n", label, group.Repeat)
			} else {
				fmt.Printf("    %s\n", label)
			}
		}
	}
	fmt.Println("  Active type instantiations (outermost first):")
	printGroups(path.Outer)
	if path.Omitted != 0 {
		fmt.Printf("    … %d middle frames omitted\n", path.Omitted)
	}
	printGroups(path.Inner)
	fmt.Printf("    Blocked: %s\n", site(path.Blocked))
}

func typewakeUsageError(message string) int {
	fmt.Fprintln(os.Stderr, "typewake:", message)
	return 2
}

func typewakeConfig(sys *osSys, cache *tsc.ExtendedConfigCache, fileName, project string) (*tsoptions.ParsedCommandLine, error) {
	if project != "" {
		project = tspath.GetNormalizedAbsolutePath(project, sys.GetCurrentDirectory())
		if sys.FS().DirectoryExists(project) {
			project = tspath.CombinePaths(project, "tsconfig.json")
		}
	} else {
		for dir := tspath.GetDirectoryPath(fileName); ; dir = tspath.GetDirectoryPath(dir) {
			candidate := tspath.CombinePaths(dir, "tsconfig.json")
			if sys.FS().FileExists(candidate) {
				project = candidate
				break
			}
			if dir == tspath.GetDirectoryPath(dir) {
				break
			}
		}
	}
	if project == "" {
		return tsoptions.ParseCommandLine([]string{"--strict", fileName}, sys), nil
	}

	config, errors := tsoptions.GetParsedCommandLineOfConfigFile(project, nil, nil, sys, cache)
	if config != nil {
		errors = append(errors, config.Errors...)
	}
	if len(errors) != 0 {
		report := tsc.CreateDiagnosticReporter(sys, os.Stderr, locale.Default, &core.CompilerOptions{})
		for _, diagnostic := range errors {
			report(diagnostic)
		}
		return nil, fmt.Errorf("could not load %s", project)
	}
	return config, nil
}

func printTypewakeEvents(c *checker.Checker, events []checker.TypewakeEvent, aliases, find string, omitted int) {
	var matching []string
	for _, alias := range strings.Split(aliases, ",") {
		if name := strings.TrimSpace(alias); name != "" {
			matching = append(matching, name)
		}
	}

	outcomes := make(map[uint64]checker.TypewakeEvent)
	depths := make(map[uint64]int)
	for _, event := range events {
		if event.Kind == "result" || event.Kind == "tail" {
			outcomes[event.Step] = event
		}
	}

	type branch struct {
		index    int
		priority int
	}
	var branches []branch
	type location struct {
		file string
		line int
	}
	seen := make(map[location]bool)
	hidden, deferred := 0, 0
	for i, event := range events {
		if event.Kind == "result" || event.Kind == "tail" || event.Kind == "extra-true" {
			continue
		}
		depth := 0
		if event.Parent != 0 {
			depth = depths[event.Parent] + 1
		}
		depths[event.Step] = depth
		if event.Kind == "deferred" {
			deferred++
			continue
		}
		if len(matching) != 0 && !slices.Contains(matching, event.Alias) &&
			!slices.Contains(matching, event.Alias+":"+strconv.Itoa(event.Line)) {
			hidden++
			continue
		}
		if find != "" && !typewakeStepHasValue(event, outcomes[event.Step], find) {
			hidden++
			continue
		}

		priority := 1
		if len(matching) == 0 {
			at := location{event.File, event.Line}
			if seen[at] {
				priority = 2
			}
			seen[at] = true
			if event.Kind == "intersection-never" {
				priority = 0
			}
			if event.Kind == "true" {
				for _, value := range event.Infer {
					if find == "" || find == value {
						priority = 0
						break
					}
				}
			}
		}
		branches = append(branches, branch{i, priority})
	}

	const maxShown = 24
	if len(branches) > maxShown {
		slices.SortStableFunc(branches, func(a, b branch) int { return a.priority - b.priority })
		hidden += len(branches) - maxShown
		branches = branches[:maxShown]
		slices.SortFunc(branches, func(a, b branch) int { return a.index - b.index })
	}
	for _, branch := range branches {
		event := events[branch.index]
		indent := strings.Repeat("  ", min(depths[event.Step], 8)+1)
		if len(matching) != 0 || find != "" {
			indent = "  "
		}
		event.Check = c.TypewakeDisplayCheck(event)
		printTypewakeStep(event, outcomes[event.Step], indent, true)
	}
	if len(branches) == 0 && find != "" {
		fmt.Printf("  No recorded branch contains %s.\n", find)
	} else if len(events) == 0 {
		fmt.Println("  No conditional evaluation recorded for this reference.")
	} else if len(branches) == 0 || hidden > 0 {
		fmt.Printf("  %d other branches, %d deferred checks; --json shows the trace.\n", hidden, deferred)
	}
	if omitted > 0 {
		fmt.Printf("  Trace limit reached: %d additional events omitted.\n", omitted)
	}
}

func printTypewakeStep(event, outcome checker.TypewakeEvent, indent string, numbered bool) {
	prefix := indent
	if numbered {
		prefix += fmt.Sprintf("#%d ", event.Step)
	}
	if event.Kind == "intersection-never" {
		fmt.Printf("%s%s:%d: %s with %s reduced to %s\n", prefix, tspath.GetBaseFileName(event.File), event.Line, event.Pattern, event.Check, event.Result)
		return
	}
	branch := event.Kind
	if event.AlsoTrue && event.Kind == "false" {
		branch = "true + false"
	}
	if outcome.Kind == "tail" {
		branch += " (next conditional)"
	} else if outcome.Result != "" {
		branch += " → " + outcome.Result
	}
	name := typewakeAlias(event)
	extends := event.Pattern
	if event.Extends != "" && !strings.Contains(event.Extends, "#") && !strings.Contains(extends, "infer ") {
		extends = event.Extends
	}
	fmt.Printf("%s%s (%s:%d): %s extends %s → %s\n", prefix, name, tspath.GetBaseFileName(event.File), event.Line, event.Check, extends, branch)
	if event.Kind == "true" && len(event.Infer) != 0 {
		bindings := make([]string, 0, len(event.Infer))
		for key, value := range event.Infer {
			bindings = append(bindings, key+" = "+value)
		}
		slices.Sort(bindings)
		fmt.Printf("%s  %s\n", indent, strings.Join(bindings, ", "))
	}
}

func typewakeAlias(event checker.TypewakeEvent) string {
	if event.Alias == "" {
		return "conditional"
	}
	return event.Alias
}

func replayTypewakeTrace(events []checker.TypewakeEvent, omitted int, why func(uint64) []*ast.Diagnostic) int {
	var decisions []checker.TypewakeEvent
	steps := make(map[uint64]checker.TypewakeEvent)
	outcomes := make(map[uint64]checker.TypewakeEvent)
	for _, event := range events {
		switch event.Kind {
		case "result", "tail":
			outcomes[event.Step] = event
		case "extra-true":
			continue
		default:
			steps[event.Step] = event
			if event.Kind != "deferred" {
				decisions = append(decisions, event)
			}
		}
	}
	if len(decisions) == 0 {
		fmt.Println("  No resolved branches recorded. Use --json to inspect deferred checks.")
		return 0
	}
	if omitted > 0 {
		fmt.Printf("  Trace limit reached: %d additional events omitted.\n", omitted)
	}
	fmt.Println("typewake replay. Type 'help' for commands.")

	index := 0
	show := func() {
		event := decisions[index]
		fmt.Printf("[%d/%d] ", index+1, len(decisions))
		printTypewakeStep(event, outcomes[event.Step], "", false)
	}
	show()
	in := bufio.NewScanner(os.Stdin)
	for {
		fmt.Print("(typewake) ")
		if !in.Scan() {
			fmt.Println()
			if err := in.Err(); err != nil {
				return typewakeUsageError(err.Error())
			}
			return 0
		}
		input := strings.TrimSpace(in.Text())
		args := strings.Fields(input)
		if len(args) == 0 {
			continue
		}
		argument := strings.TrimSpace(input[len(args[0]):])
		switch args[0] {
		case "until", "goto":
			if len(args) != 2 {
				fmt.Println("Usage: until ALIAS[:LINE] or goto STEP")
				continue
			}
		case "find":
			if argument == "" {
				fmt.Println("Usage: find TYPE")
				continue
			}
		case "origin":
			if len(args) > 2 {
				fmt.Println("Usage: origin [check|extends|result|INFER_NAME]")
				continue
			}
		default:
			if argument != "" {
				fmt.Println("This command takes no arguments. Type 'help' for commands.")
				continue
			}
		}

		next := index + 1
		switch args[0] {
		case "quit", "q":
			return 0
		case "help", "h":
			fmt.Println("step: next recorded branch")
			fmt.Println("back: previous recorded branch")
			fmt.Println("next: skip branches nested under this one")
			fmt.Println("where: show this branch and its enclosing checks")
			fmt.Println("why: explain the failed comparison at this step")
			fmt.Println("until ALIAS[:LINE]: jump to a later branch")
			fmt.Println("find TYPE: jump to a later branch with this displayed type")
			fmt.Println("origin [check|extends|result|INFER_NAME]: show earlier returns of the same checker type")
			fmt.Println("goto STEP: jump to a step listed by origin")
			fmt.Println("quit: leave typewake")
			continue
		case "why":
			printTypewakeWhy(decisions[index], why, false)
			continue
		case "where", "w":
			for at := decisions[index]; at.Step != 0; at = steps[at.Parent] {
				fmt.Printf("  %s (%s:%d)\n", typewakeAlias(at), tspath.GetBaseFileName(at.File), at.Line)
			}
			continue
		case "origin":
			printTypewakeOrigins(events, steps, decisions[index], outcomes[decisions[index].Step], argument)
			continue
		case "find":
			for next < len(decisions) && !typewakeStepHasValue(decisions[next], outcomes[decisions[next].Step], argument) {
				next++
			}
			if next == len(decisions) {
				fmt.Println("No later branch contains " + argument + ".")
				continue
			}
		case "goto":
			step, err := strconv.ParseUint(argument, 10, 64)
			if err == nil {
				next = slices.IndexFunc(decisions, func(event checker.TypewakeEvent) bool { return event.Step == step })
			}
			if err != nil || next < 0 {
				fmt.Println("No resolved branch with step " + argument + ".")
				continue
			}
		case "step", "s":
		case "back", "b":
			if index == 0 {
				fmt.Println("Start of trace.")
				continue
			}
			next = index - 1
		case "next", "n":
			for next < len(decisions) {
				parent := decisions[next].Parent
				for parent != 0 && parent != decisions[index].Step {
					parent = steps[parent].Parent
				}
				if parent == 0 {
					break
				}
				next++
			}
		case "until":
			for next < len(decisions) {
				event := decisions[next]
				if args[1] == event.Alias || args[1] == event.Alias+":"+strconv.Itoa(event.Line) {
					break
				}
				next++
			}
			if next == len(decisions) {
				fmt.Println("No later branch matches " + args[1] + ".")
				continue
			}
		default:
			fmt.Println("Unknown command. Type 'help' for commands.")
			continue
		}

		if next == len(decisions) {
			fmt.Println("End of trace.")
			continue
		}
		index = next
		show()
	}
}

func typewakeStepHasValue(event, outcome checker.TypewakeEvent, value string) bool {
	if value == event.Check || value == event.Extends || value == outcome.Result || value == event.Result {
		return true
	}
	if event.Kind == "true" {
		for _, inferred := range event.Infer {
			if value == inferred {
				return true
			}
		}
	}
	return false
}

func printTypewakeOrigins(events []checker.TypewakeEvent, steps map[uint64]checker.TypewakeEvent, decision, outcome checker.TypewakeEvent, role string) {
	var id uint64
	var value string
	switch role {
	case "", "check":
		id, value = decision.CheckID, decision.Check
	case "extends":
		id, value = decision.ExtendsID, decision.Extends
	case "result":
		id, value = outcome.ResultID, outcome.Result
		if decision.Kind == "intersection-never" {
			id, value = decision.ResultID, decision.Result
		}
	default:
		if decision.Kind == "true" {
			id, value = decision.InferIDs[role], decision.Infer[role]
		}
	}
	if id == 0 {
		fmt.Println("No recorded value for that slot.")
		return
	}

	// A check may have resolved through several iterations of the same conditional.
	chain := make(map[uint64]bool)
	for step := decision.Step; step != 0; step = steps[step].Previous {
		chain[step] = true
	}

	var nested, elsewhere []checker.TypewakeEvent
	for _, event := range events {
		if event.Step == decision.Step && (role != "result" && event.Kind == decision.Kind || role == "result" && event.Kind == "result") {
			break
		}
		if event.Kind != "result" || event.ResultID != id || steps[event.Step].Kind == "deferred" {
			continue
		}
		parent := event.Parent
		for parent != 0 && !chain[parent] {
			parent = steps[parent].Parent
		}
		if parent != 0 {
			nested = append(nested, event)
		} else {
			elsewhere = append(elsewhere, event)
		}
	}
	if len(nested)+len(elsewhere) == 0 {
		fmt.Printf("No earlier conditional returned %s (type #%d).\n", value, id)
		return
	}

	fmt.Printf("Earlier returns of %s (type #%d; shared type identity can have multiple sources):\n", value, id)
	for _, group := range []struct {
		label  string
		events []checker.TypewakeEvent
	}{
		{"inside this evaluation", nested},
		{"elsewhere in the trace", elsewhere},
	} {
		for i := len(group.events) - 1; i >= max(0, len(group.events)-3); i-- {
			event := group.events[i]
			fmt.Printf("  step %d: %s (%s:%d), %s\n", event.Step, typewakeAlias(event), tspath.GetBaseFileName(event.File), event.Line, group.label)
		}
	}
}

type typewakeDiagnostic struct {
	Code         int32                `json:"code"`
	Line         int                  `json:"line,omitempty"`
	Column       int                  `json:"column,omitempty"`
	InNestedCall bool                 `json:"inNestedCall,omitzero"`
	Message      string               `json:"message"`
	Details      []typewakeDiagnostic `json:"details,omitempty"`
}

func typewakeDiagnostics(messages []*ast.Diagnostic) []typewakeDiagnostic {
	var details []typewakeDiagnostic
	for _, message := range messages {
		details = append(details, typewakeDiagnostic{Code: message.Code(), Message: message.Localize(locale.Default), Details: typewakeDiagnostics(message.MessageChain())})
	}
	return details
}

func printTypewakeWhy(event checker.TypewakeEvent, why func(uint64) []*ast.Diagnostic, outputJSON bool) int {
	details := typewakeDiagnostics(why(event.Step))
	note := ""
	if event.Kind == "intersection-never" {
		note = fmt.Sprintf("The checker instantiated %s as %s at %s:%d and reduced the intersection to %s.", event.Pattern, event.Check, tspath.GetBaseFileName(event.File), event.Line, event.Result)
	} else if len(details) == 0 && (len(event.InferCandidates) == 0 || event.Kind != "true") {
		note = "The checker has no failed comparison to explain at this step."
		if event.Kind == "false" && !event.AlsoTrue {
			note = "The checker rejected this comparison but did not provide a diagnostic."
		}
	}
	if outputJSON {
		out := struct {
			SchemaVersion   int                              `json:"schemaVersion"`
			Step            uint64                           `json:"step"`
			Branch          string                           `json:"branch"`
			AlsoTrue        bool                             `json:"alsoTrue,omitzero"`
			Diagnostics     []typewakeDiagnostic             `json:"diagnostics,omitempty"`
			Note            string                           `json:"note,omitempty"`
			InferCandidates []checker.TypewakeInferCandidate `json:"inferCandidates,omitempty"`
		}{1, event.Step, event.Kind, event.AlsoTrue, details, note, event.InferCandidates}
		if err := json.MarshalEncode(jsontext.NewEncoder(os.Stdout, jsontext.AllowInvalidUTF8(true)), out); err != nil {
			return typewakeUsageError(err.Error())
		}
		return 0
	}
	for _, candidate := range event.InferCandidates {
		fmt.Printf("  %s = %s; candidate %s from %s\n", candidate.Parameter, candidate.Binding, candidate.Type, candidate.Position)
	}
	if note != "" {
		fmt.Println(note)
	} else {
		printTypewakeDiagnostics(details, "  ")
	}
	return 0
}

func printTypewakeDiagnostics(details []typewakeDiagnostic, indent string) {
	for _, detail := range details {
		fmt.Println(indent + detail.Message)
		printTypewakeDiagnostics(detail.Details, indent+"  ")
	}
}

func printTypewakeCall(c *checker.Checker, file *ast.SourceFile, node *ast.Node, inputFileName string, outputJSON bool) int {
	call, target, enclosing, diagnostics := c.TypewakeCheckCall(context.Background(), node)
	if target == nil {
		return typewakeUsageError("no recursive return cycle through an assignment was recorded here; point inside the call to inspect it")
	}
	fromDeclaration := node != target
	node = target
	start := scanner.GetTokenPosOfNode(node, file, false)
	line, col := scanner.GetECMALineAndUTF16CharacterOfPosition(file, start)
	source := scanner.GetTextOfNode(node)
	details := []*ast.Diagnostic{}
	enclosingDetails := []*ast.Diagnostic{}
	for _, diagnostic := range compiler.SortAndDeduplicateDiagnostics(diagnostics) {
		if diagnostic.Pos() >= start && diagnostic.End() <= node.End() {
			details = append(details, diagnostic)
			continue
		}
		if diagnostic.Pos() <= start && diagnostic.End() >= node.End() {
			enclosingDetails = append(enclosingDetails, diagnostic)
			continue
		}
		if enclosing != nil {
			for ancestor := node.Parent; ancestor != nil; ancestor = ancestor.Parent {
				if diagnostic.Pos() == scanner.GetTokenPosOfNode(ancestor, file, false) {
					enclosingDetails = append(enclosingDetails, diagnostic)
					break
				}
				if ancestor == enclosing {
					name := ast.GetNameOfDeclaration(enclosing)
					if name != nil && diagnostic.Pos() == scanner.GetTokenPosOfNode(name, file, false) {
						enclosingDetails = append(enclosingDetails, diagnostic)
					}
					break
				}
			}
		}
	}

	locate := func(messages []*ast.Diagnostic) []typewakeDiagnostic {
		result := typewakeDiagnostics(messages)
		for i, message := range messages {
			line, column := scanner.GetECMALineAndUTF16CharacterOfPosition(file, message.Pos())
			result[i].Line, result[i].Column = line+1, int(column)+1
		}
		return result
	}
	callDiagnostics, enclosingDiagnostics := locate(details), locate(enclosingDetails)
	hasLocalDiagnostic := false
	for i, diagnostic := range details {
		inner := astnav.GetTouchingToken(file, diagnostic.Pos())
		for inner != nil && !ast.IsCallExpression(inner) && !ast.IsNewExpression(inner) {
			inner = inner.Parent
		}
		if inner != nil && inner != node && diagnostic.End() <= inner.End() && diagnostic.Pos() >= scanner.GetTokenPosOfNode(inner, file, false) {
			for parent := inner.Parent; parent != nil; parent = parent.Parent {
				if parent == node {
					callDiagnostics[i].InNestedCall = true
					break
				}
			}
		}
		hasLocalDiagnostic = hasLocalDiagnostic || !callDiagnostics[i].InNestedCall
	}

	type calleeInitializer struct {
		Line   int    `json:"line"`
		Column int    `json:"column"`
		Source string `json:"source"`
	}
	var initializer *calleeInitializer
	if len(details) != 0 {
		if init := c.TypewakeCalleeInitializer(node); init != nil {
			line, col := scanner.GetECMALineAndUTF16CharacterOfPosition(file, scanner.GetTokenPosOfNode(init, file, false))
			initializer = &calleeInitializer{line + 1, int(col) + 1, scanner.GetTextOfNode(init)}
		}
	}

	if outputJSON {
		out := struct {
			SchemaVersion int    `json:"schemaVersion"`
			File          string `json:"file"`
			Line          int    `json:"line"`
			Column        int    `json:"column"`
			Source        string `json:"source"`
			checker.TypewakeCall
			CalleeInitializer    *calleeInitializer   `json:"calleeInitializer,omitempty"`
			Diagnostics          []typewakeDiagnostic `json:"diagnostics"`
			EnclosingDiagnostics []typewakeDiagnostic `json:"enclosingDiagnostics,omitempty"`
		}{1, file.FileName(), line + 1, int(col) + 1, source, call, initializer, append([]typewakeDiagnostic{}, callDiagnostics...), enclosingDiagnostics}
		encoder := jsontext.NewEncoder(os.Stdout, jsontext.EscapeForJS(true), jsontext.AllowInvalidUTF8(true))
		if err := json.MarshalEncode(encoder, out, json.Deterministic(true)); err != nil {
			return typewakeUsageError(err.Error())
		}
		return 0
	}

	if fromDeclaration {
		fmt.Printf("Recursive call at %d:%d: %s\n", line+1, col+1, source)
	} else {
		fmt.Println(source)
	}
	type mismatch struct {
		line, column, index int
		actual, expected    string
	}
	shown := make(map[mismatch]bool)
	for _, item := range call.Rejected {
		shown[mismatch{item.Line, item.Column, item.Index, item.Actual, item.Expected}] = true
		fmt.Printf("  rejected argument %d at %d:%d: %s\n", item.Index, item.Line, item.Column, item.Argument)
		fmt.Printf("    actual:   %s\n    expected: %s\n", item.Actual, item.Expected)
		for _, arg := range item.Bindings {
			printTypewakeCallBinding("    ", arg)
		}
	}

	if call.ContextualType != "" {
		label := "contextual type"
		if call.ContextualType == call.InferenceSource {
			label = "contextual type used for return inference"
		}
		fmt.Printf("  %s: %s\n", label, call.ContextualType)
	}
	if call.InferenceSource != "" && call.InferenceSource != call.ContextualType {
		fmt.Printf("  return inference from: %s\n", call.InferenceSource)
	}
	for _, binding := range call.Bindings {
		printTypewakeCallBinding("  ", binding)
	}
	if cycle := call.ReturnCycle; cycle != nil {
		fmt.Printf("  return inference cycle: reading %s at %d:%d follows the assignment at %d:%d to narrow %s. This call asks for the same function's return type before it is known.\n",
			cycle.Variable, cycle.ReadLine, cycle.ReadColumn, cycle.AssignmentLine, cycle.AssignmentColumn, cycle.DeclaredType)
	}
	switch {
	case len(call.Rejected) != 0:
		fmt.Printf("  return type after error: %s\n", call.ReturnType)
	case hasLocalDiagnostic:
		fmt.Printf("  return type: %s\n", call.ReturnType)
	default:
		fmt.Printf("  call returns: %s\n", call.ReturnType)
	}
	if selected := call.SelectedOverload; selected != nil {
		check := "subtype"
		if selected.Relation == "assignable" {
			check = "assignability"
		}
		fmt.Printf("  selected overload (%s check): %s", check, selected.Signature)
		if selected.File != "" {
			name := selected.File
			if name == file.FileName() {
				name = inputFileName
			}
			fmt.Printf(" at %s:%d:%d", name, selected.Line, selected.Column)
		}
		fmt.Println()
	}
	if call.EnclosingReturn != "" {
		fmt.Printf("  enclosing function returns: %s\n", call.EnclosingReturn)
	}
	for _, diagnostic := range enclosingDiagnostics {
		fmt.Printf("  enclosing TS%d at %d:%d: %s\n", diagnostic.Code, diagnostic.Line, diagnostic.Column, diagnostic.Message)
	}
	for _, diagnostic := range callDiagnostics {
		scope := ""
		if diagnostic.InNestedCall {
			scope = " in nested call"
		}
		fmt.Printf("  TS%d%s at %d:%d: %s\n", diagnostic.Code, scope, diagnostic.Line, diagnostic.Column, diagnostic.Message)
	}
	if initializer != nil {
		fmt.Printf("  callee gets its type from %s:%d:%d: %s\n", inputFileName, initializer.Line, initializer.Column, initializer.Source)
	}

	for _, item := range call.CandidateMismatches {
		key := mismatch{item.Line, item.Column, item.Index, item.Actual, item.Expected}
		if shown[key] {
			continue
		}
		shown[key] = true
		if len(call.Rejected) == 0 {
			fmt.Printf("  Earlier %s check rejected argument %d (%d:%d): %s → %s\n", item.Relation, item.Index, item.Line, item.Column, item.Actual, item.Expected)
		} else {
			fmt.Printf("  Another overload check rejected argument %d (%d:%d): %s → %s\n", item.Index, item.Line, item.Column, item.Actual, item.Expected)
		}
	}
	return 0
}

func printTypewakeCallBinding(indent string, b checker.TypewakeCallBinding) {
	fmt.Printf("%s%s = %s", indent, b.Name, b.Type)
	if b.Origin != "" {
		origin := b.Origin
		if origin == "contextual-return" {
			origin = "from the expected return type"
		}
		fmt.Printf(" (%s)", origin)
	}
	fmt.Println()

	if len(b.CovariantCandidates) == 1 && b.CovariantCandidates[0] == b.Type && len(b.ContravariantCandidates) == 0 {
		return
	}
	if len(b.CovariantOrigins) != 0 {
		fmt.Printf("%s  covariant candidates (deeper matches first):\n", indent)
		for _, candidate := range b.CovariantOrigins {
			fmt.Printf("%s    %s", indent, candidate.Type)
			if candidate.UnionArm != "" {
				fmt.Printf(" ← %s", candidate.UnionArm)
			}
			fmt.Printf(" (depth %d)\n", candidate.Depth)
		}
	} else if len(b.CovariantCandidates) != 0 {
		fmt.Printf("%s  covariant candidates: %s\n", indent, strings.Join(b.CovariantCandidates, "; "))
	}
	if len(b.ContravariantCandidates) != 0 {
		fmt.Printf("%s  contravariant candidates: %s\n", indent, strings.Join(b.ContravariantCandidates, "; "))
	}
	if b.CovariantMerge != nil {
		detail := b.CovariantMerge.Rule
		if detail == "subtype-scan" {
			detail = "subtype scan: keeps the earlier type unless a later one is its supertype"
		}
		fmt.Printf("%s  covariant merge (%s): %s\n", indent, detail, b.CovariantMerge.Result)
	}
	if b.OmittedCandidates != 0 {
		fmt.Printf("%s  %d more candidates omitted\n", indent, b.OmittedCandidates)
	}
}

func printTypewakeRelationCosts(c *checker.Checker, file *ast.SourceFile, outputJSON bool) int {
	out := c.TypewakeRelationCosts(context.Background(), file)
	if outputJSON {
		encoder := jsontext.NewEncoder(os.Stdout, jsontext.EscapeForJS(true), jsontext.AllowInvalidUTF8(true))
		if err := json.MarshalEncode(encoder, out, json.Deterministic(true)); err != nil {
			return typewakeUsageError(err.Error())
		}
		return 0
	}
	if len(out.ConstraintChecks)+len(out.CompatibilityChecks) == 0 {
		fmt.Println("No recorded type comparisons instantiated types in this file.")
		return 0
	}
	if len(out.ConstraintChecks) > 0 {
		fmt.Println("Inferred type argument constraint comparisons, ranked by instantiations excluding nested comparisons:")
	}
	for _, item := range out.ConstraintChecks {
		at := item.At
		fmt.Printf("%d:%d-%d:%d %s: %d instantiations", at.Line, at.Column, at.EndLine, at.EndColumn, item.Parameter, item.OwnedInstantiations)
		if item.OwnedInstantiations != item.InclusiveInstantiations {
			fmt.Printf(" (%d including nested comparisons)", item.InclusiveInstantiations)
		}
		fmt.Printf("\n  %s → %s (%s)\n", item.Inferred, item.Constraint, item.Outcome)
		if decl := item.ParameterDeclaration; decl != nil {
			fmt.Printf("  Declared at %s:%d:%d\n", decl.File, decl.Line, decl.Column)
		}
		printTypewakeMemberCosts(item.Members)
	}
	if out.OmittedChecks != 0 {
		fmt.Printf("%d more comparisons omitted.\n", out.OmittedChecks)
	}
	if len(out.CompatibilityChecks) > 0 {
		fmt.Println("Compatibility checks for assignments, arguments, and returns:")
		for _, item := range out.CompatibilityChecks {
			at := item.At
			fmt.Printf("%d:%d-%d:%d: %d instantiations", at.Line, at.Column, at.EndLine, at.EndColumn, item.OwnedInstantiations)
			if item.OwnedInstantiations != item.InclusiveInstantiations {
				fmt.Printf(" (%d including nested comparisons)", item.InclusiveInstantiations)
			}
			fmt.Printf("\n  %s → %s (%s)\n", item.Source, item.Target, item.Outcome)
			printTypewakeMemberCosts(item.Members)
		}
		if out.OmittedCompatibilityChecks != 0 {
			fmt.Printf("%d more comparisons omitted.\n", out.OmittedCompatibilityChecks)
		}
	}
	return 0
}

func printTypewakeMemberCosts(members []checker.TypewakeMemberCost) {
	for _, member := range members {
		fmt.Printf("  %s: %d instantiations in this member", member.Name, member.OwnedInstantiations)
		if d := member.Declaration; d != nil {
			fmt.Printf(" (%s:%d:%d)", d.File, d.Line, d.Column)
		}
		fmt.Println()
		if len(member.ExamplePath) > 1 {
			fmt.Printf("    Example comparison path: %s\n", strings.Join(member.ExamplePath, " → "))
		}
	}
}

func printTypewakeRelations(c *checker.Checker, file *ast.SourceFile, line int, outputJSON bool) int {
	hits, omitted, unions := c.TypewakeRelationAtLine(context.Background(), file, line)
	if outputJSON {
		out := struct {
			SchemaVersion int                               `json:"schemaVersion"`
			File          string                            `json:"file"`
			Line          int                               `json:"line"`
			Hits          []checker.TypewakeRelationHit     `json:"hits"`
			Omitted       int                               `json:"omitted"`
			Unions        []checker.TypewakeUnionComparison `json:"unions,omitempty"`
		}{1, file.FileName(), line + 1, hits, omitted, unions}
		encoder := jsontext.NewEncoder(os.Stdout, jsontext.EscapeForJS(true), jsontext.AllowInvalidUTF8(true))
		if err := json.MarshalEncode(encoder, out, json.Deterministic(true)); err != nil {
			return typewakeUsageError(err.Error())
		}
		return 0
	}
	if len(hits) == 0 && len(unions) == 0 {
		fmt.Printf("No union comparison or cross-pair cache hit recorded on line %d.\n", line+1)
	}
	for _, union := range unions {
		fmt.Printf("%d:%d assignability %s: %s → %s\n", union.At.Line, union.At.Column, union.Outcome, union.At.Source, union.At.Target)
		reported := union.DiagnosticType
		for _, arm := range union.Arms {
			name := arm.Type
			if arm.Label != "" {
				name = arm.Label
				if arm.Type == union.DiagnosticType {
					reported = name
				}
			}
			outcome := arm.Outcome
			if outcome == "recursive-assumption" {
				outcome = "accepted provisionally during recursion"
			}
			if witness := arm.Rejection; witness != nil {
				fmt.Printf("  %s: %s at %s\n", name, outcome, strings.Join(witness.Path, "."))
				if witness.Source != "" && (union.SourceLabel == "" || union.SourceLabel == arm.Label) {
					fmt.Printf("    compared %s → %s\n", witness.Source, witness.Target)
				}
			} else {
				fmt.Printf("  %s: %s\n", name, outcome)
			}
		}
		if union.OmittedArms != 0 {
			fmt.Printf("  %d more arm comparisons omitted\n", union.OmittedArms)
		}
		if union.DiagnosticType != "" {
			fmt.Printf("  Member shown in the compiler diagnostic: %s\n", reported)
		}
	}
	if len(unions) != 0 && len(hits)+omitted != 0 {
		fmt.Printf("Also reused %d earlier comparisons; see --json for details.\n", len(hits)+omitted)
		return 0
	}
	for _, hit := range hits {
		outcome := "rejected"
		if hit.Accepted {
			outcome = "accepted"
		}
		fmt.Printf("%d:%d %s %s: %s → %s\n", hit.At.Line, hit.At.Column, hit.Relation, outcome, hit.At.Source, hit.At.Target)
		fmt.Printf("  cached at %d:%d: %s → %s\n", hit.From.Line, hit.From.Column, hit.From.Source, hit.From.Target)
	}
	if omitted != 0 {
		fmt.Printf("%d additional hits omitted\n", omitted)
	}
	return 0
}

func printTypewakeFlow(c *checker.Checker, file *ast.SourceFile, node *ast.Node, outputJSON bool) int {
	resolved, steps, omitted, diagnostics := c.TypewakeFlowAt(context.Background(), file, node)
	var resolvedType string
	if len(resolved) == 1 {
		resolvedType, resolved = resolved[0], nil
	}
	start := scanner.GetTokenPosOfNode(node, file, false)
	line, column := scanner.GetECMALineAndUTF16CharacterOfPosition(file, start)
	details := make([]typewakeDiagnostic, 0)
	for _, diagnostic := range compiler.SortAndDeduplicateDiagnostics(diagnostics) {
		if diagnostic.File() == file && diagnostic.Pos() < node.End() && diagnostic.End() >= start {
			details = append(details, typewakeDiagnostics([]*ast.Diagnostic{diagnostic})...)
		}
	}
	if outputJSON {
		out := struct {
			SchemaVersion int                        `json:"schemaVersion"`
			File          string                     `json:"file"`
			Line          int                        `json:"line"`
			Column        int                        `json:"column"`
			Reference     string                     `json:"reference"`
			Type          string                     `json:"type,omitempty"`
			TypesObserved []string                   `json:"typesObserved,omitempty"`
			Steps         []checker.TypewakeFlowStep `json:"steps"`
			Omitted       int                        `json:"omitted"`
			Diagnostics   []typewakeDiagnostic       `json:"diagnostics"`
		}{1, file.FileName(), line + 1, int(column) + 1, node.Text(), resolvedType, resolved, steps, omitted, details}
		encoder := jsontext.NewEncoder(os.Stdout, jsontext.EscapeForJS(true), jsontext.AllowInvalidUTF8(true))
		if err := json.MarshalEncode(encoder, out, json.Deterministic(true)); err != nil {
			return typewakeUsageError(err.Error())
		}
		return 0
	}
	if resolvedType != "" {
		fmt.Printf("%d:%d %s: %s\n", line+1, int(column)+1, node.Text(), resolvedType)
	} else if len(resolved) != 0 {
		fmt.Printf("%d:%d %s had different types across checks: %s\n", line+1, int(column)+1, node.Text(), strings.Join(resolved, "; "))
	}
	if len(steps) == 0 {
		fmt.Printf("No narrowing steps recorded for %s at %d:%d.\n", node.Text(), line+1, int(column)+1)
	}
	for _, s := range steps {
		switch s.Kind {
		case "loop-provisional":
			fmt.Printf("Loop at %d:%d temporarily had type %s while reading %d:%d.\n", s.Line, s.Column, s.Result, s.ReferenceLine, s.ReferenceColumn)
			continue
		case "loop-cache-write":
			fmt.Printf("The loop at %d:%d saved %s while checking the read at %d:%d.\n", s.Line, s.Column, s.Result, s.ReferenceLine, s.ReferenceColumn)
			continue
		case "loop-cache-read":
			fmt.Printf("The read at %d:%d reused %s saved for the loop at %d:%d.\n", s.ReferenceLine, s.ReferenceColumn, s.Result, s.Line, s.Column)
			continue
		case "loop-computed":
			fmt.Printf("The read at %d:%d computed %s for the loop at %d:%d.\n", s.ReferenceLine, s.ReferenceColumn, s.Result, s.Line, s.Column)
			continue
		}
		fmt.Printf("%d:%d %s ", s.Line, s.Column, s.Kind)
		switch s.Kind {
		case "conditional":
			fmt.Printf("(%s): if true: %s", s.Condition, s.WhenTrue)
			if s.WhenTrueOrigin != "" {
				fmt.Printf(" (%s)", s.WhenTrueOrigin)
			}
			fmt.Printf("; if false: %s", s.WhenFalse)
			if s.WhenFalseOrigin != "" {
				fmt.Printf(" (%s)", s.WhenFalseOrigin)
			}
			fmt.Printf("; result: %s", s.Result)
			if s.RetainedArm != "" {
				fmt.Printf(" (retained %s arm's type)", s.RetainedArm)
			}
			fmt.Println()
		case "inferred-initializer":
			fmt.Printf("inferred %s", s.Result)
			if s.InitializerOrigin != "" {
				fmt.Printf(" (%s)", s.InitializerOrigin)
			}
			fmt.Println()
		case "assignment":
			fmt.Printf("declared %s, assigned %s → %s\n", s.Declared, s.Assigned, s.Result)
		default:
			fmt.Printf("(%s): %s → %s\n", s.Condition, s.Before, s.Result)
		}
	}
	if omitted > 0 {
		fmt.Printf("%d additional observations omitted\n", omitted)
	}
	for _, diagnostic := range details {
		fmt.Printf("TS%d: %s\n", diagnostic.Code, diagnostic.Message)
	}
	return 0
}
