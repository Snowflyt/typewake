package checker

import (
	"cmp"
	"context"
	"slices"
	"strconv"

	"github.com/microsoft/TypeScript/tsc/internal/ast"
	"github.com/microsoft/TypeScript/tsc/internal/scanner"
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
			value := c.typewakeLiteralLabel(arm.target, property.Name())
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
			return property.Name(), labels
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

type TypewakeRelationSpan struct {
	File      string `json:"file"`
	Line      int    `json:"line"`
	Column    int    `json:"column"`
	EndLine   int    `json:"endLine"`
	EndColumn int    `json:"endColumn"`
}

type TypewakeMemberCost struct {
	Name                string                `json:"name"`
	Declaration         *TypewakeRelationSpan `json:"declaration,omitempty"`
	OwnedInstantiations uint32                `json:"ownedInstantiations"`
	ExamplePath         []string              `json:"examplePath"`
}

type TypewakeConstraintCost struct {
	At                      TypewakeRelationSpan  `json:"at"`
	Parameter               string                `json:"parameter"`
	ParameterDeclaration    *TypewakeRelationSpan `json:"parameterDeclaration,omitempty"`
	Inferred                string                `json:"inferred"`
	Constraint              string                `json:"constraint"`
	Outcome                 string                `json:"outcome"`
	OwnedInstantiations     uint32                `json:"ownedInstantiations"`
	InclusiveInstantiations uint32                `json:"inclusiveInstantiations"`
	Members                 []TypewakeMemberCost  `json:"members,omitempty"`
}

type TypewakeCompatibilityCost struct {
	Stage                   string               `json:"stage,omitempty"`
	Kind                    string               `json:"kind,omitempty"`
	At                      TypewakeRelationSpan `json:"at"`
	Source                  string               `json:"source"`
	Target                  string               `json:"target"`
	Outcome                 string               `json:"outcome"`
	OwnedInstantiations     uint32               `json:"ownedInstantiations"`
	InclusiveInstantiations uint32               `json:"inclusiveInstantiations"`
	Members                 []TypewakeMemberCost `json:"members,omitempty"`
}

type TypewakeRelationCostReport struct {
	SchemaVersion              int                         `json:"schemaVersion"`
	File                       string                      `json:"file"`
	Line                       int                         `json:"line,omitempty"`
	FileCheckInstantiations    uint32                      `json:"fileCheckInstantiations"`
	ConstraintChecks           []TypewakeConstraintCost    `json:"constraintChecks"`
	OmittedChecks              int                         `json:"omittedChecks"`
	CompatibilityChecks        []TypewakeCompatibilityCost `json:"compatibilityChecks,omitempty"`
	OmittedCompatibilityChecks int                         `json:"omittedCompatibilityChecks,omitempty"`
}

type typewakeCostCheck struct {
	node             *ast.Node
	parameter        *ast.Symbol
	source, target   *Type
	result           Ternary
	owned, inclusive uint32
	members          []typewakeMemberTally
	kind             string
}

type TypewakeProjectCostFile struct {
	File                string `json:"file"`
	OwnedInstantiations uint64 `json:"ownedInstantiations"`
}

type TypewakeProjectCostSite struct {
	At                  TypewakeRelationSpan `json:"at"`
	OwnedInstantiations uint32               `json:"ownedInstantiations"`
}

type typewakeProjectFileCost struct {
	file         *ast.SourceFile
	owned        uint64
	hottest      *ast.Node
	hottestOwned uint32
}

type typewakeRelationCosts struct {
	project                    map[*ast.SourceFile]*typewakeProjectFileCost
	file                       *ast.SourceFile
	line                       int
	active                     *typewakeCostFrame
	constraints, compatibility typewakeRankedChecks
}

type typewakeRankedChecks struct {
	top            [8]typewakeCostCheck
	retained, seen int
}

type typewakeMemberKey struct {
	name        string
	declaration *ast.Node
	anonymous   *ast.Symbol // Without a declaration, equal names do not identify the same member.
}

type typewakeMemberFrame struct {
	symbol          *ast.Symbol
	start, children uint32
}

type typewakeMemberTally struct {
	key            typewakeMemberKey
	owned, largest uint32
	path           []string
}

type typewakeCostFrame struct {
	collect  bool
	children uint32
	stack    []typewakeMemberFrame
	indices  map[typewakeMemberKey]int
	tallies  []typewakeMemberTally
}

func (f *typewakeCostFrame) enterMember(symbol *ast.Symbol, start uint32) {
	f.stack = append(f.stack, typewakeMemberFrame{symbol: symbol, start: start})
}

func (f *typewakeCostFrame) leaveMember(c *Checker) {
	last := len(f.stack) - 1
	call := f.stack[last]
	inclusive := c.TotalInstantiationCount - call.start
	if last > 0 {
		f.stack[last-1].children += inclusive
	}
	owned := inclusive - call.children
	if owned != 0 {
		symbol := call.symbol
		key := typewakeMemberKey{name: symbol.Name(), declaration: symbol.ValueDeclaration()}
		if key.declaration == nil && len(symbol.Declarations()) > 0 {
			key.declaration = symbol.Declarations()[0]
		}
		if key.declaration == nil {
			key.anonymous = symbol
		}
		if f.indices == nil {
			f.indices = make(map[typewakeMemberKey]int)
		}
		i, seen := f.indices[key]
		if !seen {
			i = len(f.tallies)
			f.indices[key] = i
			f.tallies = append(f.tallies, typewakeMemberTally{key: key})
		}
		row := &f.tallies[i]
		row.owned += owned
		// Keep one concrete dynamic route: the visit with the most self work.
		if owned > row.largest {
			row.largest = owned
			row.path = row.path[:0]
			for j, m := range f.stack {
				if len(f.stack) > 7 && j == 3 {
					row.path = append(row.path, "…")
				}
				if len(f.stack) <= 7 || j < 3 || j >= len(f.stack)-3 {
					row.path = append(row.path, m.symbol.Name())
				}
			}
		}
	}
	f.stack = f.stack[:last]
}

func typewakeRankedMembers(tallies []typewakeMemberTally) []TypewakeMemberCost {
	slices.SortStableFunc(tallies, func(a, b typewakeMemberTally) int {
		if a.owned > b.owned {
			return -1
		}
		if a.owned < b.owned {
			return 1
		}
		return 0
	})
	var members []TypewakeMemberCost
	for _, t := range tallies[:min(3, len(tallies))] {
		m := TypewakeMemberCost{Name: t.key.name, OwnedInstantiations: t.owned, ExamplePath: t.path}
		if node := t.key.declaration; node != nil && node.Pos() >= 0 {
			if file := ast.GetSourceFileOfNode(node); file != nil {
				span := typewakeRelationSpan(file, node)
				m.Declaration = &span
			}
		}
		members = append(members, m)
	}
	return members
}

func (capture *typewakeRankedChecks) remember(check typewakeCostCheck) {
	capture.seen++
	for i := 0; i < len(capture.top); i++ {
		if i == capture.retained || check.owned > capture.top[i].owned {
			copy(capture.top[i+1:], capture.top[i:])
			capture.top[i] = check
			capture.retained = min(capture.retained+1, len(capture.top))
			return
		}
	}
}

func (capture *typewakeRelationCosts) tracks(file *ast.SourceFile) bool {
	return file != nil && (capture.project != nil || file == capture.file)
}

func (capture *typewakeRelationCosts) remember(file *ast.SourceFile, check typewakeCostCheck, ranked *typewakeRankedChecks) {
	if capture.project == nil {
		ranked.remember(check)
		return
	}
	row := capture.project[file]
	if row == nil {
		row = &typewakeProjectFileCost{file: file}
		capture.project[file] = row
	}
	row.owned += uint64(check.owned)
	if check.owned > row.hottestOwned {
		row.hottest, row.hottestOwned = check.node, check.owned
	}
}

func (capture *typewakeRelationCosts) includes(node *ast.Node) bool {
	if capture.line == 0 {
		return true
	}
	line, _ := scanner.GetECMALineAndUTF16CharacterOfPosition(capture.file, scanner.GetTokenPosOfNode(node, capture.file, false))
	return line+1 == capture.line
}

func (c *Checker) typewakeCompareInferenceConstraint(n *InferenceContext, parameter, source, target *Type) Ternary {
	capture := c.typewakeRelationCosts
	if capture == nil {
		return n.compareTypes(source, target, false)
	}
	node := c.currentNode
	var file *ast.SourceFile
	if node != nil {
		file = ast.GetSourceFileOfNode(node)
	}
	parent := capture.active
	frame := &typewakeCostFrame{collect: capture.project == nil && capture.tracks(file)}
	capture.active = frame
	start := c.TotalInstantiationCount
	result := n.compareTypes(source, target, false)
	inclusive := c.TotalInstantiationCount - start

	// Subtract direct children before scope filtering or ranking. Their work
	// must not be attributed to this comparison even if they are not shown.
	owned := inclusive - frame.children
	capture.active = parent
	if parent != nil {
		parent.children += inclusive
		// A nested constraint is outside its enclosing member's self cost,
		// even if the nested constraint is from another source file.
		if n := len(parent.stack); n != 0 {
			parent.stack[n-1].children += inclusive
		}
	}
	if owned != 0 && capture.tracks(file) && capture.includes(node) {
		capture.remember(file, typewakeCostCheck{node, parameter.Symbol(), source, target, result, owned, inclusive, frame.tallies, ""}, &capture.constraints)
	}
	return result
}

func (c *Checker) typewakeCheckCompatibility(source, target *Type, relation *Relation, anchor *ast.Node, kind string) bool {
	capture := c.typewakeRelationCosts
	// Nested work stays inside the active comparison. Only the explicit
	// check's first attempt is timed; error elaboration is a separate step.
	if capture == nil || capture.active != nil ||
		(relation != c.assignableRelation && (kind != "assertion" || relation != c.comparableRelation)) ||
		anchor == nil {
		return c.isTypeRelatedTo(source, target, relation)
	}
	file := ast.GetSourceFileOfNode(anchor)
	if !capture.tracks(file) {
		return c.isTypeRelatedTo(source, target, relation)
	}
	frame := &typewakeCostFrame{collect: capture.project == nil}
	capture.active = frame
	start := c.TotalInstantiationCount
	ok := c.isTypeRelatedTo(source, target, relation)
	capture.active = nil
	inclusive := c.TotalInstantiationCount - start
	if owned := inclusive - frame.children; owned != 0 && capture.includes(anchor) {
		result := TernaryFalse
		if ok {
			result = TernaryTrue
		}
		capture.remember(file, typewakeCostCheck{anchor, nil, source, target, result, owned, inclusive, frame.tallies, kind}, &capture.compatibility)
	}
	return ok
}

func typewakeRelationSpan(file *ast.SourceFile, node *ast.Node) TypewakeRelationSpan {
	line, column := scanner.GetECMALineAndUTF16CharacterOfPosition(file, scanner.GetTokenPosOfNode(node, file, false))
	endLine, endColumn := scanner.GetECMALineAndUTF16CharacterOfPosition(file, node.End())
	return TypewakeRelationSpan{string(file.FileName()), line + 1, int(column) + 1, endLine + 1, int(endColumn) + 1}
}

// Capture only the supplied semantic check. Its caller controls source order.
func (c *Checker) TypewakeProjectRelationCosts(check func()) ([]TypewakeProjectCostFile, *TypewakeProjectCostSite) {
	capture := &typewakeRelationCosts{project: make(map[*ast.SourceFile]*typewakeProjectFileCost)}
	func() {
		c.typewakeRelationCosts = capture
		defer func() { c.typewakeRelationCosts = nil }()
		check()
	}()

	rows := make([]*typewakeProjectFileCost, 0, len(capture.project))
	for _, row := range capture.project {
		rows = append(rows, row)
	}
	slices.SortFunc(rows, func(a, b *typewakeProjectFileCost) int {
		if diff := cmp.Compare(b.owned, a.owned); diff != 0 {
			return diff
		}
		return cmp.Compare(a.file.FileName(), b.file.FileName())
	})
	files := make([]TypewakeProjectCostFile, 0, len(rows))
	for _, row := range rows {
		files = append(files, TypewakeProjectCostFile{string(row.file.FileName()), row.owned})
	}
	var next *TypewakeProjectCostSite
	if len(rows) != 0 {
		best := rows[0]
		next = &TypewakeProjectCostSite{typewakeRelationSpan(best.file, best.hottest), best.hottestOwned}
	}
	return files, next
}

func (c *Checker) TypewakeRelationCosts(ctx context.Context, file *ast.SourceFile, line int) TypewakeRelationCostReport {
	capture := &typewakeRelationCosts{file: file, line: line}
	start := c.TotalInstantiationCount
	func() {
		c.typewakeRelationCosts = capture
		defer func() { c.typewakeRelationCosts = nil }()
		c.GetDiagnostics(ctx, file)
	}()
	out := TypewakeRelationCostReport{
		SchemaVersion:              1,
		File:                       string(file.FileName()),
		Line:                       line,
		FileCheckInstantiations:    c.TotalInstantiationCount - start,
		ConstraintChecks:           make([]TypewakeConstraintCost, 0, capture.constraints.retained),
		OmittedChecks:              capture.constraints.seen - capture.constraints.retained,
		OmittedCompatibilityChecks: capture.compatibility.seen - capture.compatibility.retained,
	}

	// Rendering can run checker queries. Capture and the counter snapshot have
	// already finished, and formatting is limited to the retained comparisons.
	format := func(t *Type) string {
		return c.TypeToStringEx(t, nil, TypeFormatFlagsAllowUniqueESSymbolType|TypeFormatFlagsUseAliasDefinedOutsideCurrentScope, &VerbosityContext{MaxTruncationLength: 120})
	}
	for _, check := range capture.constraints.top[:capture.constraints.retained] {
		item := TypewakeConstraintCost{
			Members:                 typewakeRankedMembers(check.members),
			At:                      typewakeRelationSpan(file, check.node),
			Parameter:               "<anonymous>",
			Inferred:                format(check.source),
			Constraint:              format(check.target),
			Outcome:                 typewakeOutcome(check.result),
			OwnedInstantiations:     check.owned,
			InclusiveInstantiations: check.inclusive,
		}
		if check.parameter != nil {
			item.Parameter = check.parameter.Name()
			if len(check.parameter.Declarations()) != 0 {
				node := check.parameter.Declarations()[0]
				if declarationFile := ast.GetSourceFileOfNode(node); declarationFile != nil && node.Pos() >= 0 {
					span := typewakeRelationSpan(declarationFile, node)
					item.ParameterDeclaration = &span
				}
			}
		}
		out.ConstraintChecks = append(out.ConstraintChecks, item)
	}
	for _, check := range capture.compatibility.top[:capture.compatibility.retained] {
		stage, outcome := "", typewakeOutcome(check.result)
		if check.kind == "assertion" {
			// This is the initial reverse overlap test, not the cast’s final result.
			stage, outcome = "initial-overlap", strconv.FormatBool(check.result == TernaryTrue)
		}
		out.CompatibilityChecks = append(out.CompatibilityChecks, TypewakeCompatibilityCost{
			Kind:                    check.kind,
			Stage:                   stage,
			At:                      typewakeRelationSpan(file, check.node),
			Source:                  format(check.source),
			Target:                  format(check.target),
			Outcome:                 outcome,
			OwnedInstantiations:     check.owned,
			InclusiveInstantiations: check.inclusive,
			Members:                 typewakeRankedMembers(check.members),
		})
	}
	return out
}
