package checker

import (
	"context"
	"slices"

	"github.com/microsoft/TypeScript/tsc/internal/ast"
	"github.com/microsoft/TypeScript/tsc/internal/scanner"
)

const maxTypewakeFlowSteps = 100

// These are observations during one diagnostics pass, not a reconstruction of the CFG.
type TypewakeFlowStep struct {
	Kind              string `json:"kind"`
	Line              int    `json:"line"`
	Column            int    `json:"column"`
	Condition         string `json:"condition,omitempty"`
	Declared          string `json:"declared,omitempty"`
	Assigned          string `json:"assigned,omitempty"`
	WhenTrue          string `json:"whenTrue,omitempty"`
	WhenFalse         string `json:"whenFalse,omitempty"`
	WhenTrueOrigin    string `json:"whenTrueOrigin,omitempty"`
	WhenFalseOrigin   string `json:"whenFalseOrigin,omitempty"`
	RetainedArm       string `json:"retainedArm,omitempty"`
	InitializerOrigin string `json:"initializerOrigin,omitempty"`
	Before            string `json:"before,omitempty"`
	ReferenceLine     int    `json:"referenceLine,omitzero"`
	ReferenceColumn   int    `json:"referenceColumn,omitzero"`
	Result            string `json:"result"`
}

type typewakeFlowStep struct {
	kind                  string
	node                  *ast.Node
	first, second, result *Type
	reference             *ast.Node
}

type typewakeLoopValue struct {
	step        typewakeFlowStep
	provisional typewakeFlowStep
}

type typewakeFlowCapture struct {
	readTypes     []*Type
	loopValues    map[FlowLoopKey]typewakeLoopValue
	loopReentries map[CacheHashKey]*typewakeFlowStep
	reference     *ast.Node
	file          *ast.SourceFile
	initializers  map[*ast.Node]typewakeFlowStep
	inferred      map[*ast.Node]typewakeFlowStep
	steps         []typewakeFlowStep
	omitted       int
}

func (f *typewakeFlowCapture) conditional(node *ast.Node, whenTrue, whenFalse, result *Type) {
	decl := node.Parent
	if decl == nil || !ast.IsVariableDeclaration(decl) || decl.Initializer() != node || !ast.IsIdentifier(decl.Name()) || decl.Name().Text() != f.reference.Text() || ast.GetSourceFileOfNode(node) != f.file {
		return
	}
	s := typewakeFlowStep{"conditional", node, whenTrue, whenFalse, result, nil}
	old, ok := f.initializers[node]
	if !ok || old == s {
		f.initializers[node] = s
	} else {
		// Different checks of this AST node disagree; do not guess which produced the assignment.
		f.initializers[node] = typewakeFlowStep{}
	}
}

func (f *typewakeFlowCapture) infer(decl *ast.Node, initializerType, result *Type) {
	if !ast.IsVariableDeclaration(decl) || decl.Type() != nil || ast.IsInJSFile(decl) ||
		ast.GetCombinedNodeFlags(decl)&ast.NodeFlagsBlockScoped != ast.NodeFlagsConst || !ast.IsIdentifier(decl.Name()) ||
		decl.Name().Text() != f.reference.Text() || ast.GetSourceFileOfNode(decl) != f.file {
		return
	}
	init := decl.Initializer()
	if ast.IsConditionalExpression(init) || ast.IsObjectLiteralExpression(init) {
		f.inferred[decl] = typewakeFlowStep{"inferred-initializer", init, initializerType, nil, result, nil}
	}
}

func (c *Checker) typewakeFlowDeclaration(reference *ast.Node) *ast.Node {
	if decl := reference.Parent; decl != nil && ast.IsVariableDeclaration(decl) && decl.Name() == reference {
		return decl
	}
	// Resolve only through the symbol the checker actually used for this reference.
	if symbol := c.getResolvedSymbolOrNil(reference); symbol != nil {
		return symbol.ValueDeclaration()
	}
	return nil
}

func (c *Checker) typewakeFlowOrigin(node *ast.Node, t *Type) string {
	if ast.IsObjectLiteralExpression(ast.SkipParentheses(node)) && isObjectLiteralType(t) {
		return "object literal"
	}
	if t == c.unknownEmptyObjectType {
		return "implicit empty object from narrowing unknown"
	}
	return ""
}

func (f *typewakeFlowCapture) assignment(node *ast.Node, declared, assigned, result *Type) {
	if ast.IsVariableDeclaration(node) {
		if s, ok := f.initializers[node.Initializer()]; ok && s.result == assigned {
			f.add(s)
		}
	}
	f.add(typewakeFlowStep{"assignment", node, declared, assigned, result, nil})
}

func (f *typewakeFlowCapture) read(reference *ast.Node, result *Type) {
	if reference != f.reference {
		return
	}
	if len(f.readTypes) < maxTypewakeFlowSteps && !slices.Contains(f.readTypes, result) {
		f.readTypes = append(f.readTypes, result)
	}
}

func (f *typewakeFlowCapture) watchesLoop(reference *ast.Node) bool {
	return ast.IsIdentifier(f.reference) && ast.IsIdentifier(reference) &&
		reference.Text() == f.reference.Text() && ast.GetSourceFileOfNode(reference) == f.file
}

func (f *typewakeFlowCapture) loopCacheRead(key FlowLoopKey, reference *ast.Node, value *Type) {
	if reference != f.reference {
		return
	}
	if origin, ok := f.loopValues[key]; ok && origin.step.result == value {
		f.add(origin.provisional)
		f.add(origin.step)
	}
	f.add(typewakeFlowStep{kind: "loop-cache-read", node: key.flowNode.Node, result: value, reference: reference})
}

func (f *typewakeFlowCapture) add(s typewakeFlowStep) {
	if s.node == nil || ast.GetSourceFileOfNode(s.node) != f.file || slices.Contains(f.steps, s) {
		return
	}
	if len(f.steps) >= maxTypewakeFlowSteps {
		f.omitted++
		return
	}
	f.steps = append(f.steps, s)
}

func (c *Checker) TypewakeFlowAt(ctx context.Context, file *ast.SourceFile, reference *ast.Node) ([]string, []TypewakeFlowStep, int, []*ast.Diagnostic) {
	f := &typewakeFlowCapture{
		reference: reference, file: file,
		initializers:  make(map[*ast.Node]typewakeFlowStep),
		inferred:      make(map[*ast.Node]typewakeFlowStep),
		loopValues:    make(map[FlowLoopKey]typewakeLoopValue),
		loopReentries: make(map[CacheHashKey]*typewakeFlowStep),
	}
	var diagnostics []*ast.Diagnostic
	func() {
		c.typewakeFlow = f
		defer func() { c.typewakeFlow = nil }()
		diagnostics = c.GetDiagnostics(ctx, file)
	}()
	inferred, observed := f.inferred[c.typewakeFlowDeclaration(reference)]
	if observed {
		// Match the conditional from this initializer check, not a contextual alternate check.
		s := f.initializers[inferred.node]
		prefix := make([]typewakeFlowStep, 0, len(f.steps)+2)
		if s.node != nil && s.result == inferred.first {
			prefix = append(prefix, s)
			f.steps = slices.DeleteFunc(f.steps, func(step typewakeFlowStep) bool { return step == s })
		}
		if len(prefix) == 0 || s.result != inferred.result {
			prefix = append(prefix, inferred)
		}
		f.steps = append(prefix, f.steps...)
		if len(f.steps) > maxTypewakeFlowSteps {
			f.omitted += len(f.steps) - maxTypewakeFlowSteps
			f.steps = f.steps[:maxTypewakeFlowSteps]
		}
	}

	steps := make([]TypewakeFlowStep, 0, len(f.steps))
	for _, raw := range f.steps {
		line, column := scanner.GetECMALineAndUTF16CharacterOfPosition(file, scanner.GetTokenPosOfNode(raw.node, file, false))
		s := TypewakeFlowStep{Kind: raw.kind, Line: line + 1, Column: int(column) + 1, Result: c.TypeToString(raw.result)}
		if raw.reference != nil {
			line, column := scanner.GetECMALineAndUTF16CharacterOfPosition(file, scanner.GetTokenPosOfNode(raw.reference, file, false))
			s.ReferenceLine, s.ReferenceColumn = line+1, int(column)+1
		}
		switch s.Kind {
		case "loop-provisional", "loop-cache-write", "loop-cache-read", "loop-computed":
		case "conditional":
			cond := raw.node.AsConditionalExpression()
			s.Condition = scanner.GetTextOfNode(cond.Condition)
			s.WhenTrue, s.WhenFalse = c.TypeToString(raw.first), c.TypeToString(raw.second)
			if raw.node == inferred.node {
				s.WhenTrueOrigin = c.typewakeFlowOrigin(cond.WhenTrue, raw.first)
				s.WhenFalseOrigin = c.typewakeFlowOrigin(cond.WhenFalse, raw.second)
				if raw.first != raw.second {
					switch raw.result {
					case raw.first:
						s.RetainedArm = "true"
					case raw.second:
						s.RetainedArm = "false"
					}
				}
			}
		case "inferred-initializer":
			s.InitializerOrigin = c.typewakeFlowOrigin(raw.node, raw.first)
		case "assignment":
			s.Declared, s.Assigned = c.TypeToString(raw.first), c.TypeToString(raw.second)
		default:
			s.Condition, s.Before = scanner.GetTextOfNode(raw.node), c.TypeToString(raw.first)
		}
		if len(steps) == 0 || steps[len(steps)-1] != s {
			steps = append(steps, s)
		}
	}
	resolved := make([]string, 0, len(f.readTypes))
	for _, t := range f.readTypes {
		text := c.TypeToString(t)
		if !slices.Contains(resolved, text) {
			resolved = append(resolved, text)
		}
	}
	return resolved, steps, f.omitted, diagnostics
}
