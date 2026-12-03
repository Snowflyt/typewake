package checker

import (
	"context"
	"slices"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/scanner"
)

// These are observations during one diagnostics pass, not a reconstruction of the CFG.
type TypewakeFlowStep struct {
	Kind      string `json:"kind"`
	Line      int    `json:"line"`
	Column    int    `json:"column"`
	Condition string `json:"condition,omitempty"`
	Declared  string `json:"declared,omitempty"`
	Assigned  string `json:"assigned,omitempty"`
	WhenTrue  string `json:"whenTrue,omitempty"`
	WhenFalse string `json:"whenFalse,omitempty"`
	Before    string `json:"before,omitempty"`
	Result    string `json:"result"`
}

type typewakeFlowStep struct {
	kind                  string
	node                  *ast.Node
	first, second, result *Type
}

type typewakeFlowCapture struct {
	reference    *ast.Node
	file         *ast.SourceFile
	initializers map[*ast.Node]typewakeFlowStep
	steps        []typewakeFlowStep
	omitted      int
}

func (f *typewakeFlowCapture) conditional(node *ast.Node, whenTrue, whenFalse, result *Type) {
	decl := node.Parent
	if decl == nil || !ast.IsVariableDeclaration(decl) || decl.Initializer() != node || !ast.IsIdentifier(decl.Name()) || decl.Name().Text() != f.reference.Text() || ast.GetSourceFileOfNode(node) != f.file {
		return
	}
	s := typewakeFlowStep{"conditional", node, whenTrue, whenFalse, result}
	old, ok := f.initializers[node]
	if !ok || old == s {
		f.initializers[node] = s
	} else {
		// Different checks of this AST node disagree; do not guess which produced the assignment.
		f.initializers[node] = typewakeFlowStep{}
	}
}

func (f *typewakeFlowCapture) assignment(node *ast.Node, declared, assigned, result *Type) {
	if ast.IsVariableDeclaration(node) {
		if s, ok := f.initializers[node.Initializer()]; ok && s.result == assigned {
			f.add(s)
		}
	}
	f.add(typewakeFlowStep{"assignment", node, declared, assigned, result})
}

func (f *typewakeFlowCapture) add(s typewakeFlowStep) {
	if s.node == nil || ast.GetSourceFileOfNode(s.node) != f.file || slices.Contains(f.steps, s) {
		return
	}
	if len(f.steps) >= 100 {
		f.omitted++
		return
	}
	f.steps = append(f.steps, s)
}

func (c *Checker) TypewakeFlowAt(ctx context.Context, file *ast.SourceFile, reference *ast.Node) ([]TypewakeFlowStep, int, []*ast.Diagnostic) {
	f := &typewakeFlowCapture{reference: reference, file: file, initializers: make(map[*ast.Node]typewakeFlowStep)}
	var diagnostics []*ast.Diagnostic
	func() {
		c.typewakeFlow = f
		defer func() { c.typewakeFlow = nil }()
		diagnostics = c.GetDiagnostics(ctx, file)
	}()
	steps := make([]TypewakeFlowStep, 0, len(f.steps))
	for _, raw := range f.steps {
		line, column := scanner.GetECMALineAndUTF16CharacterOfPosition(file, scanner.GetTokenPosOfNode(raw.node, file, false))
		s := TypewakeFlowStep{Kind: raw.kind, Line: line + 1, Column: int(column) + 1, Result: c.TypeToString(raw.result)}
		switch s.Kind {
		case "conditional":
			s.Condition = scanner.GetTextOfNode(raw.node.AsConditionalExpression().Condition)
			s.WhenTrue, s.WhenFalse = c.TypeToString(raw.first), c.TypeToString(raw.second)
		case "assignment":
			s.Declared, s.Assigned = c.TypeToString(raw.first), c.TypeToString(raw.second)
		default:
			s.Condition, s.Before = scanner.GetTextOfNode(raw.node), c.TypeToString(raw.first)
		}
		steps = append(steps, s)
	}
	return steps, f.omitted, diagnostics
}
