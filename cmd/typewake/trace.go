package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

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

func runTypewakeTrace(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: typewake-tsc trace FILE:LINE:COLUMN [--project TSCONFIG] [--match ALIAS[:LINE],... | --json | --interactive]")
		return 2
	}
	var project, aliases string
	var outputJSON, interactive bool
	flags := flag.NewFlagSet("trace", flag.ContinueOnError)
	flags.StringVar(&project, "project", "", "path to a tsconfig.json")
	flags.StringVar(&aliases, "match", "", "aliases to show, optionally followed by a source line")
	flags.BoolVar(&outputJSON, "json", false, "emit the complete trace as JSON")
	flags.BoolVar(&interactive, "interactive", false, "step through the captured trace at a command prompt")
	if flags.Parse(args[1:]) != nil {
		return 2
	}
	if flags.NArg() != 0 || (outputJSON && interactive) || (aliases != "" && (outputJSON || interactive)) {
		return typewakeUsageError("unexpected arguments; choose at most one of --match, --json, and --interactive")
	}
	// Split from the right so a Windows drive letter stays part of the path.
	location, colText, ok := splitTypewakePosition(args[0])
	fileName, lineText, found := splitTypewakePosition(location)
	line, lineErr := strconv.ParseUint(lineText, 10, 31)
	col, colErr := strconv.ParseUint(colText, 10, 31)
	if !ok || !found || fileName == "" || lineErr != nil || colErr != nil || line == 0 || col == 0 {
		return typewakeUsageError("expected FILE:LINE:COLUMN with positive line and column")
	}

	sys := newSystem()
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

	l := int(line) - 1
	if l >= len(file.ECMALineMap()) {
		return typewakeUsageError("line is outside the file")
	}
	position := scanner.ComputePositionOfLineAndUTF16Character(file.ECMALineMap(), l, core.UTF16Offset(col-1), file.Text(), true)
	actualLine, actualColumn := scanner.GetECMALineAndUTF16CharacterOfPosition(file, position)
	if actualLine != l || actualColumn != core.UTF16Offset(col-1) {
		return typewakeUsageError("column is outside the line or splits a UTF-16 surrogate pair")
	}
	node := astnav.GetTouchingToken(file, position)
	for node != nil && !ast.IsTypeReferenceNode(node) {
		node = node.Parent
	}
	if node == nil || position < scanner.GetTokenPosOfNode(node, file, false) || position >= node.End() {
		return typewakeUsageError("no type reference at that position")
	}

	c, release := program.GetTypeCheckerForFileExclusive(context.Background(), file)
	defer release()
	result, events, omitted := c.TypewakeTraceAtLocation(node)
	source := scanner.GetTextOfNode(node)
	if outputJSON {
		out := struct {
			Source  string                  `json:"source"`
			Result  string                  `json:"result"`
			Events  []checker.TypewakeEvent `json:"events"`
			Omitted int                     `json:"omitted"`
		}{Source: source, Result: result, Events: events, Omitted: omitted}
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(out); err != nil {
			return typewakeUsageError(err.Error())
		}
		return 0
	}

	fmt.Printf("%s → %s\n", source, result)
	if interactive {
		return replayTypewakeTrace(events, omitted)
	}
	printTypewakeEvents(events, aliases, omitted)
	return 0
}

func splitTypewakePosition(text string) (string, string, bool) {
	colon := strings.LastIndexByte(text, ':')
	if colon == -1 {
		return "", "", false
	}
	return text[:colon], text[colon+1:], true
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

func printTypewakeEvents(events []checker.TypewakeEvent, aliases string, omitted int) {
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

	shown, hidden, deferred := 0, 0, 0
	for _, event := range events {
		if event.Kind == "result" || event.Kind == "tail" {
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
		if shown >= 24 {
			hidden++
			continue
		}
		shown++
		indent := strings.Repeat("  ", min(depth, 8)+1)
		if len(matching) != 0 {
			indent = "  "
		}
		printTypewakeStep(event, outcomes[event.Step], indent)
	}
	if len(events) == 0 {
		fmt.Println("  No conditional evaluation recorded for this reference.")
	} else if shown == 0 || hidden > 0 {
		fmt.Printf("  %d other branches, %d deferred checks; --json shows the trace.\n", hidden, deferred)
	}
	if omitted > 0 {
		fmt.Printf("  Trace limit reached: %d additional events omitted.\n", omitted)
	}
}

func printTypewakeStep(event, outcome checker.TypewakeEvent, indent string) {
	branch := event.Kind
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
	fmt.Printf("%s%s (%s:%d): %s extends %s → %s\n", indent, name, tspath.GetBaseFileName(event.File), event.Line, event.Check, extends, branch)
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

func replayTypewakeTrace(events []checker.TypewakeEvent, omitted int) int {
	var decisions []checker.TypewakeEvent
	steps := make(map[uint64]checker.TypewakeEvent)
	outcomes := make(map[uint64]checker.TypewakeEvent)
	for _, event := range events {
		switch event.Kind {
		case "result", "tail":
			outcomes[event.Step] = event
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
	fmt.Println("Typewake replay. Type 'help' for commands.")

	index := 0
	show := func() {
		event := decisions[index]
		fmt.Printf("[%d/%d] ", index+1, len(decisions))
		printTypewakeStep(event, outcomes[event.Step], "")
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
		args := strings.Fields(in.Text())
		if len(args) == 0 {
			continue
		}
		if (args[0] != "until" && len(args) != 1) || (args[0] == "until" && len(args) != 2) {
			fmt.Println("Expected one command. Use 'until ALIAS[:LINE]' to jump.")
			continue
		}

		next := index + 1
		switch args[0] {
		case "quit", "q":
			return 0
		case "help", "h":
			fmt.Println("step: next recorded branch")
			fmt.Println("next: skip branches nested under this one")
			fmt.Println("where: show this branch and its enclosing checks")
			fmt.Println("until ALIAS[:LINE]: jump to a later branch")
			fmt.Println("quit: leave Typewake")
			continue
		case "where", "w":
			for at := decisions[index]; at.Step != 0; at = steps[at.Parent] {
				fmt.Printf("  %s (%s:%d)\n", typewakeAlias(at), tspath.GetBaseFileName(at.File), at.Line)
			}
			continue
		case "step", "s":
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
