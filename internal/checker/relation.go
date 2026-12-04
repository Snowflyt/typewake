package checker

import (
	"context"
	"slices"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/scanner"
)

type TypewakeRelationSite struct {
	Line   int    `json:"line"`
	Column int    `json:"column"`
	Source string `json:"source"`
	Target string `json:"target"`
}

type TypewakeRelationHit struct {
	Relation string               `json:"relation"`
	Accepted bool                 `json:"accepted"`
	At       TypewakeRelationSite `json:"at"`
	From     TypewakeRelationSite `json:"from"`
}

type typewakeRelationKey struct {
	relation *Relation
	id       CacheHashKey
}

type typewakeRelationHit struct {
	name     string
	accepted bool
	at, from typewakeComparison
}

type TypewakeRejection struct {
	Path   []string `json:"path"`
	Source string   `json:"source,omitempty"`
	Target string   `json:"target,omitempty"`
}

type TypewakeUnionArm struct {
	Type      string             `json:"type"`
	Label     string             `json:"label,omitempty"`
	Phase     string             `json:"phase"`
	Outcome   string             `json:"outcome"`
	Rejection *TypewakeRejection `json:"rejection,omitempty"`
}

type TypewakeUnionComparison struct {
	At             TypewakeRelationSite `json:"at"`
	Outcome        string               `json:"outcome"`
	Arms           []TypewakeUnionArm   `json:"arms,omitempty"`
	OmittedArms    int                  `json:"omittedArms,omitzero"`
	DiagnosticType string               `json:"diagnosticType,omitempty"`
	DiagnosticRule string               `json:"diagnosticRule,omitempty"`
	SourceLabel    string               `json:"sourceLabel,omitempty"`
}

type typewakeUnionArm struct {
	target    *Type
	phase     string
	result    Ternary
	path      []string
	rejection typewakeRejection
}

type typewakeRejection struct {
	path           []string
	source, target *Type
}

func (arm *typewakeUnionArm) reject(source, target *Type) {
	if len(arm.rejection.path) == 0 && len(arm.path) != 0 {
		arm.rejection = typewakeRejection{slices.Clone(arm.path), source, target}
	}
}

// Keep only paths observed while checks that returned false were active.
func (arm *typewakeUnionArm) enter(name string) typewakeRejection {
	previous := arm.rejection
	arm.path = append(arm.path, name)
	arm.rejection = typewakeRejection{}
	return previous
}

func (arm *typewakeUnionArm) leave(previous typewakeRejection, result Ternary) {
	if result != TernaryFalse {
		arm.rejection = previous
	} else {
		arm.reject(nil, nil)
	}
	arm.path = arm.path[:len(arm.path)-1]
}

type typewakeUnionComparison struct {
	typewakeComparison
	result         Ternary
	arms           []typewakeUnionArm
	omitted        int
	diagnostic     *Type
	diagnosticRule string
}

func (c *Checker) typewakeUnionAt(node *ast.Node, source, target *Type) *typewakeUnionComparison {
	capture := c.typewakeRelation
	if c.typewakeRelationNode(node) == nil || scanner.GetECMALineOfPosition(capture.file, scanner.GetTokenPosOfNode(node, capture.file, false)) != capture.line || len(capture.unions) == 16 {
		return nil
	}
	trace := &typewakeUnionComparison{typewakeComparison: typewakeComparison{source, target, node}}
	capture.unions = append(capture.unions, trace)
	return trace
}

func typewakeOutcome(result Ternary) string {
	switch result {
	case TernaryTrue:
		return "accepted"
	case TernaryMaybe:
		return "recursive-assumption"
	case TernaryUnknown:
		return "unknown"
	default:
		return "rejected"
	}
}

type typewakeRelationCapture struct {
	assignment typewakeComparison
	unions     []*typewakeUnionComparison
	file       *ast.SourceFile
	line       int
	origins    map[typewakeRelationKey]typewakeComparison
	hits       []typewakeRelationHit
	omitted    int
}

// Short labels use a distinct literal property on every observed member.
func (c *Checker) typewakeUnionLabels(arms []typewakeUnionArm) (string, map[*Type]string) {
	if len(arms) < 2 {
		return "", nil
	}
	for _, property := range c.getPropertiesOfType(arms[0].target) {
		labels := make(map[*Type]string)
		values := make(map[string]bool)
		for _, arm := range arms {
			if _, exists := labels[arm.target]; exists {
				continue
			}
			value := c.typewakeLiteralLabel(arm.target, property.Name)
			if value == "" {
				labels = nil
				break
			}
			if values[value] {
				labels = nil
				break
			}
			values[value] = true
			labels[arm.target] = value
		}
		if len(labels) > 1 {
			return property.Name, labels
		}
	}
	return "", nil
}

func (c *Checker) typewakeLiteralLabel(t *Type, property string) string {
	value := c.getTypeOfPropertyOfType(t, property)
	if value == nil {
		return ""
	}
	value = c.getNonUndefinedType(value)
	if value.flags&(TypeFlagsStringOrNumberLiteral|TypeFlagsBooleanLiteral) == 0 {
		return ""
	}
	return property + ": " + c.TypeToString(value)
}

func (c *Checker) TypewakeRelationAtLine(ctx context.Context, file *ast.SourceFile, line int) ([]TypewakeRelationHit, int, []TypewakeUnionComparison) {
	capture := &typewakeRelationCapture{file: file, line: line, origins: make(map[typewakeRelationKey]typewakeComparison)}
	func() {
		c.typewakeRelation = capture
		defer func() { c.typewakeRelation = nil }()
		c.GetDiagnostics(ctx, file)
	}()

	// Printing types can perform checker queries; capture is already off.
	site := func(item typewakeComparison) TypewakeRelationSite {
		line, column := scanner.GetECMALineAndUTF16CharacterOfPosition(file, scanner.GetTokenPosOfNode(item.node, file, false))
		return TypewakeRelationSite{line + 1, int(column) + 1, c.TypeToString(item.source), c.TypeToString(item.target)}
	}
	hits := make([]TypewakeRelationHit, len(capture.hits))
	for i, hit := range capture.hits {
		hits[i] = TypewakeRelationHit{hit.name, hit.accepted, site(hit.at), site(hit.from)}
	}
	var unions []TypewakeUnionComparison
	seen := make(map[typewakeComparison]int)
	for _, trace := range capture.unions {
		if len(trace.arms) == 0 && trace.diagnostic == nil {
			continue
		}
		if i, exists := seen[trace.typewakeComparison]; exists {
			if trace.diagnostic != nil && unions[i].DiagnosticType == "" {
				unions[i].DiagnosticType = c.TypeToString(trace.diagnostic)
				unions[i].DiagnosticRule = trace.diagnosticRule
			}
			continue
		}
		seen[trace.typewakeComparison] = len(unions)
		union := TypewakeUnionComparison{At: site(trace.typewakeComparison), Outcome: typewakeOutcome(trace.result), OmittedArms: trace.omitted}
		property, labels := c.typewakeUnionLabels(trace.arms)
		if property != "" {
			sourceLabel := c.typewakeLiteralLabel(trace.source, property)
			for _, label := range labels {
				if sourceLabel == label {
					union.SourceLabel = label
					break
				}
			}
		}
		for _, arm := range trace.arms {
			out := TypewakeUnionArm{Type: c.TypeToString(arm.target), Label: labels[arm.target], Phase: arm.phase, Outcome: typewakeOutcome(arm.result)}
			if witness := arm.rejection; len(witness.path) != 0 {
				out.Rejection = &TypewakeRejection{Path: witness.path}
				if witness.source != nil && witness.target != nil {
					out.Rejection.Source = c.TypeToString(witness.source)
					out.Rejection.Target = c.TypeToString(witness.target)
				}
			}
			union.Arms = append(union.Arms, out)
		}
		if trace.diagnostic != nil {
			union.DiagnosticType = c.TypeToString(trace.diagnostic)
			union.DiagnosticRule = trace.diagnosticRule
		}
		unions = append(unions, union)
	}
	return hits, capture.omitted, unions
}

func (c *Checker) typewakeRelationNode(node *ast.Node) *ast.Node {
	if node == nil {
		node = c.currentNode
	}
	if node != nil && ast.GetSourceFileOfNode(node) == c.typewakeRelation.file {
		return node
	}
	return nil
}

func (capture *typewakeRelationCapture) write(relation *Relation, id CacheHashKey, comparison typewakeComparison) {
	key := typewakeRelationKey{relation, id}
	if comparison.node == nil {
		delete(capture.origins, key)
	} else if _, exists := capture.origins[key]; exists || len(capture.origins) < typewakeMaxEvents {
		capture.origins[key] = comparison
	}
}

func (c *Checker) typewakeRelationHit(relation *Relation, id CacheHashKey, source, target *Type, node *ast.Node, result RelationComparisonResult) {
	capture := c.typewakeRelation
	origin, ok := capture.origins[typewakeRelationKey{relation, id}]
	if !ok || (origin.source == source && origin.target == target) {
		return
	}
	node = c.typewakeRelationNode(node)
	if node == nil || scanner.GetECMALineOfPosition(capture.file, scanner.GetTokenPosOfNode(node, capture.file, false)) != capture.line {
		return
	}
	var name string
	switch relation {
	case c.assignableRelation:
		name = "assignable"
	case c.subtypeRelation:
		name = "subtype"
	case c.strictSubtypeRelation:
		name = "strict subtype"
	case c.comparableRelation:
		name = "comparable"
	case c.identityRelation:
		name = "identity"
	default:
		return
	}
	hit := typewakeRelationHit{name, result&RelationComparisonResultSucceeded != 0, typewakeComparison{source, target, node}, origin}
	for _, existing := range capture.hits {
		if existing == hit {
			return
		}
	}
	if len(capture.hits) == 100 {
		capture.omitted++
		return
	}
	capture.hits = append(capture.hits, hit)
}
