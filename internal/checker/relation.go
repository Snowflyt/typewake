package checker

import (
	"context"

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

type typewakeRelationCapture struct {
	file    *ast.SourceFile
	line    int
	origins map[typewakeRelationKey]typewakeComparison
	hits    []typewakeRelationHit
	omitted int
}

func (c *Checker) TypewakeRelationAtLine(ctx context.Context, file *ast.SourceFile, line int) ([]TypewakeRelationHit, int) {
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
	return hits, capture.omitted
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
