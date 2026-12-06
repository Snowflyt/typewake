package checker

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/scanner"
)

const typewakeMaxEvents = 10000

var typewakeFile = os.Getenv("TYPEWAKE_FILE")
var typewakeSequence atomic.Uint64

type TypewakeEvent struct {
	Parent          uint64                   `json:"parent,omitzero"`
	Previous        uint64                   `json:"previous,omitzero"`
	AlsoTrue        bool                     `json:"alsoTrue,omitzero"`
	Alias           string                   `json:"alias,omitempty"`
	Pattern         string                   `json:"pattern,omitempty"`
	Step            uint64                   `json:"step"`
	Kind            string                   `json:"kind"`
	File            string                   `json:"file,omitempty"`
	Line            int                      `json:"line,omitzero"`
	Check           string                   `json:"check,omitempty"`
	Extends         string                   `json:"extends,omitempty"`
	Infer           map[string]string        `json:"infer,omitempty"`
	Result          string                   `json:"result,omitempty"`
	CheckID         uint64                   `json:"checkId,omitzero"`
	ExtendsID       uint64                   `json:"extendsId,omitzero"`
	InferIDs        map[string]uint64        `json:"inferIds,omitzero"`
	ResultID        uint64                   `json:"resultId,omitzero"`
	InferCandidates []TypewakeInferCandidate `json:"inferCandidates,omitempty"`
	checkType       *Type
}

type typewakeEvent struct {
	TypewakeEvent
	capture *typewakeCapture
	origins typewakeOrigins
}

type TypewakeInferCandidate struct {
	Parameter string `json:"parameter"`
	Binding   string `json:"binding"`
	Type      string `json:"type"`
	Position  string `json:"position"`
}

type typewakeCandidateKey struct {
	t             *Type
	contravariant bool
}

type typewakeOrigins map[*InferenceInfo]map[typewakeCandidateKey]string

func (origins typewakeOrigins) record(inference *InferenceInfo, t *Type, contravariant bool, position string) {
	if origins == nil {
		return
	}
	key := typewakeCandidateKey{t, contravariant}
	if position == "" {
		delete(origins[inference], key)
		return
	}
	if origins[inference] == nil {
		origins[inference] = make(map[typewakeCandidateKey]string)
	}
	origins[inference][key] = position
}

func typewakeNestedPosition(outer, inner string) string {
	if outer == "" {
		return inner
	}
	return outer + " → " + inner
}

type typewakeComparison struct {
	source, target *Type
	node           *ast.Node
}

type typewakeCapture struct {
	intersections map[*Type]*ast.Node
	failed        map[uint64]typewakeComparison
	explainStep   uint64
	active        uint64
	steps         uint64
	events        []TypewakeEvent
	omitted       int
}

func (c *Checker) TypewakeTypeAtLocation(node *ast.Node) *Type {
	t := c.GetTypeAtLocation(node)
	if t == nil || c.isErrorType(t) || t == c.unresolvedType {
		return nil
	}
	return t
}

func (c *Checker) TypewakeTraceAtLocation(node *ast.Node, explain bool, explainStep uint64) (*Type, []TypewakeEvent, int, func(uint64) []*ast.Diagnostic) {
	capture := &typewakeCapture{events: []TypewakeEvent{}, explainStep: explainStep}
	if explain {
		capture.failed = make(map[uint64]typewakeComparison)
	}
	var t *Type
	func() {
		c.typewake = capture
		defer func() { c.typewake = nil }()
		t = c.TypewakeTypeAtLocation(node)
	}()

	if t == nil {
		return nil, capture.events, capture.omitted, nil
	}

	return t, capture.events, capture.omitted, func(step uint64) []*ast.Diagnostic {
		comparison, ok := capture.failed[step]
		if !ok {
			return nil
		}
		// Request the compiler diagnostic after recording the evaluation, not during it.
		var messages []*ast.Diagnostic
		if c.checkTypeRelatedToEx(comparison.source, comparison.target, c.assignableRelation, comparison.node, nil, &messages) {
			return nil
		}
		return messages
	}
}

// Expand an opaque object operand for display after recording the trace.
func (c *Checker) TypewakeDisplayCheck(event TypewakeEvent) string {
	if event.checkType == nil {
		return event.Check
	}
	return c.TypeToString(event.checkType)
}

func (tr *typewakeCapture) recordIntersectionNode(t *Type, node *ast.Node) {
	if tr.intersections == nil {
		tr.intersections = make(map[*Type]*ast.Node)
	}
	if first, seen := tr.intersections[t]; !seen {
		tr.intersections[t] = node
	} else if first != node {
		// A shared checker type cannot identify which source expression was instantiated.
		tr.intersections[t] = nil
	}
}

func (tr *typewakeCapture) collapsedIntersection(t *Type, parts []*Type, result *Type) {
	node := tr.intersections[t]
	if node == nil || slices.ContainsFunc(parts, func(part *Type) bool { return part.flags&TypeFlagsNever != 0 }) {
		return
	}
	file := ast.GetSourceFileOfNode(node)
	if file == nil {
		return
	}
	inputs := make([]string, len(parts))
	for i, part := range parts {
		inputs[i] = typewakeType(part, 0)
	}
	tr.steps++
	event := typewakeEvent{capture: tr, TypewakeEvent: TypewakeEvent{
		Step: tr.steps, Parent: tr.active, Kind: "intersection-never", File: file.FileName(),
		Line:  scanner.GetECMALineOfPosition(file, scanner.GetTokenPosOfNode(node, file, false)) + 1,
		Check: strings.Join(inputs, " & "), Pattern: scanner.GetTextOfNode(node),
		Result: typewakeType(result, 0), ResultID: uint64(result.id),
	}}
	event.emit()
}

func (c *Checker) typewakeInstantiateBranch(node *ast.Node, t *Type, mapper *TypeMapper) *Type {
	if c.TypewakeLimit == nil {
		return c.instantiateType(t, mapper)
	}
	c.typewakeLimitBranches = append(c.typewakeLimitBranches, node)
	result := c.instantiateType(t, mapper)
	c.typewakeLimitBranches = c.typewakeLimitBranches[:len(c.typewakeLimitBranches)-1]
	return result
}

type typewakeInstantiationFrame struct {
	t     *Type
	alias *TypeAlias
}

type TypewakeInstantiationSite struct {
	Type   string `json:"type"`
	File   string `json:"file,omitempty"`
	Line   int    `json:"line,omitzero"`
	Column int    `json:"column,omitzero"`
}

type TypewakeInstantiationGroup struct {
	Frames []TypewakeInstantiationSite `json:"frames"`
	Repeat int                         `json:"repeat"`
}

type TypewakeInstantiationPath struct {
	Outer   []TypewakeInstantiationGroup `json:"outer"`
	Omitted int                          `json:"omitted,omitzero"`
	Inner   []TypewakeInstantiationGroup `json:"inner,omitempty"`
	Blocked TypewakeInstantiationSite    `json:"blocked"`
}

func typewakeInstantiationSymbol(t *Type) *ast.Symbol {
	if t.symbol != nil {
		return t.symbol
	}
	return t.alias.Symbol()
}

func typewakeInstantiationSite(frame typewakeInstantiationFrame) (site TypewakeInstantiationSite) {
	t := frame.t
	symbol := frame.alias.Symbol()
	if symbol == nil {
		symbol = t.alias.Symbol()
	}
	if symbol == nil && t.flags&TypeFlagsConditional != 0 {
		symbol = t.AsConditionalType().root.alias.Symbol()
	}
	if symbol == nil {
		symbol = t.symbol
	}
	if symbol != nil {
		site.Type = symbol.Name
	}
	if t.flags&TypeFlagsIndexedAccess != 0 {
		indexed := t.AsIndexedAccessType()
		symbol = typewakeInstantiationSymbol(indexed.objectType)
		object, key := "<type>", "<key>"
		if symbol != nil {
			object = symbol.Name
		}
		if index := typewakeInstantiationSymbol(indexed.indexType); index != nil {
			key = index.Name
		}
		site.Type = object + "[" + key + "]"
	}
	var node *ast.Node
	if symbol != nil && len(symbol.Declarations) != 0 {
		node = symbol.Declarations[0]
	}
	if site.Type == "" {
		if t.flags&TypeFlagsConditional != 0 {
			site.Type = "conditional type"
			node = t.AsConditionalType().root.node.AsNode()
		} else {
			site.Type = "(unnamed type)"
		}
	}
	if node != nil {
		if file := ast.GetSourceFileOfNode(node); file != nil {
			pos := scanner.GetTokenPosOfNode(node, file, false)
			line, col := scanner.GetECMALineAndUTF16CharacterOfPosition(file, pos)
			site.File, site.Line, site.Column = file.FileName(), line+1, int(col)+1
		}
	}
	return site
}

func typewakeInstantiationPath(stack []typewakeInstantiationFrame, blocked typewakeInstantiationFrame) TypewakeInstantiationPath {
	var groups []TypewakeInstantiationGroup
	for i := 0; i < len(stack); {
		width, repeat := 1, 1
		for n := 1; n <= 4 && i+2*n <= len(stack); n++ {
			k := 1
			for i+(k+1)*n <= len(stack) && slices.Equal(stack[i:i+n], stack[i+k*n:i+(k+1)*n]) {
				k++
			}
			if (k-1)*n > (repeat-1)*width {
				width, repeat = n, k
			}
		}
		frames := make([]TypewakeInstantiationSite, width)
		for j := range frames {
			frames[j] = typewakeInstantiationSite(stack[i+j])
		}
		groups = append(groups, TypewakeInstantiationGroup{Frames: frames, Repeat: repeat})
		i += width * repeat
	}
	path := TypewakeInstantiationPath{Outer: groups, Blocked: typewakeInstantiationSite(blocked)}
	if len(groups) > 12 {
		path.Outer, path.Inner = groups[:6], groups[len(groups)-6:]
		for _, group := range groups[6 : len(groups)-6] {
			path.Omitted += len(group.Frames) * group.Repeat
		}
	}
	return path
}

func (c *Checker) typewakeRecordLimit(d *ast.Diagnostic, tail int, blocked typewakeInstantiationFrame) {
	if c.TypewakeLimit == nil {
		return
	}
	if tail != 0 {
		c.TypewakeLimit(d, "tailIterations", uint32(tail), c.typewakeLimitBranches, nil)
		return
	}
	path := func() TypewakeInstantiationPath {
		var stack []typewakeInstantiationFrame
		if c.instantiationDepth != 0 {
			stack = c.typewakeInstantiationFrames[:c.instantiationDepth]
		}
		return typewakeInstantiationPath(stack, blocked)
	}
	if c.instantiationDepth == 100 {
		c.TypewakeLimit(d, "instantiationDepth", c.instantiationDepth, c.typewakeLimitBranches, path)
	}
	if c.instantiationCount >= 5_000_000 {
		c.TypewakeLimit(d, "instantiationCount", c.instantiationCount, c.typewakeLimitBranches, path)
	}
}

func typewakeStart(root *ConditionalRoot, capture *typewakeCapture, parent, previous uint64) typewakeEvent {
	if capture == nil && typewakeFile == "" {
		return typewakeEvent{}
	}
	node := root.node.CheckType
	file := ast.GetSourceFileOfNode(node)
	if file == nil || (capture == nil && filepath.Base(file.FileName()) != typewakeFile) {
		return typewakeEvent{}
	}
	line := scanner.GetECMALineOfPosition(file, scanner.GetTokenPosOfNode(node, file, false)) + 1
	if capture == nil {
		return typewakeEvent{TypewakeEvent: TypewakeEvent{Step: typewakeSequence.Add(1), File: typewakeFile, Line: line}}
	}

	var name string
	for declaration := root.node.Parent; declaration != nil; declaration = declaration.Parent {
		if ast.IsTypeAliasDeclaration(declaration) {
			name = scanner.GetTextOfNode(declaration.Name())
			break
		}
	}
	capture.steps++
	capture.active = capture.steps
	pattern := scanner.GetTextOfNode(root.node.ExtendsType)
	if strings.ContainsAny(pattern, "\r\n") || len(pattern) > 120 {
		// Keep the summary on one line; the original pattern is at the source location.
		pattern = strings.Join(strings.Fields(pattern), " ")
	}
	return typewakeEvent{
		TypewakeEvent: TypewakeEvent{
			Step: capture.steps, Parent: parent, Previous: previous, File: file.FileName(),
			Line: line, Alias: name, Pattern: pattern,
		},
		capture: capture,
	}
}

func (e typewakeEvent) explainsInference() bool {
	return e.capture != nil && e.capture.failed != nil &&
		(e.capture.explainStep == 0 || e.capture.explainStep == e.Step) && len(e.capture.events) < typewakeMaxEvents
}

func (e typewakeEvent) permissiveAssignable(c *Checker, source, target *Type, node *ast.Node) bool {
	assignable := c.isTypeAssignableTo(source, target)
	if !assignable && e.capture != nil && e.capture.failed != nil && len(e.capture.events) < typewakeMaxEvents {
		e.capture.failed[e.Step] = typewakeComparison{source, target, node}
	}
	return assignable
}

func (e typewakeEvent) decision(kind string, check, extends *Type, ctx *InferenceContext) {
	if e.Step == 0 {
		return
	}
	e.Kind = kind
	e.Check = typewakeType(check, 0)
	e.Extends = typewakeType(extends, 0)
	if e.capture != nil {
		if strings.HasPrefix(e.Check, "Object#") {
			e.checkType = check
		}
		e.CheckID = uint64(check.id)
		e.ExtendsID = uint64(extends.id)
	}
	if ctx != nil {
		for _, inference := range ctx.inferences {
			if inference.inferredType != nil {
				if e.Infer == nil {
					e.Infer = make(map[string]string)
				}
				name := ast.SymbolName(inference.typeParameter.symbol)
				e.Infer[name] = typewakeType(inference.inferredType, 0)
				if positions := e.origins[inference]; len(positions) != 0 {
					candidates := inference.candidates
					contra := len(candidates) == 0
					if contra {
						candidates = inference.contraCandidates
					}
					for _, candidate := range candidates {
						if position := positions[typewakeCandidateKey{candidate, contra}]; position != "" {
							e.InferCandidates = append(e.InferCandidates, TypewakeInferCandidate{
								Parameter: name, Binding: e.Infer[name], Type: typewakeType(candidate, 0), Position: position,
							})
						}
					}
				}
				if e.capture != nil {
					if e.InferIDs == nil {
						e.InferIDs = make(map[string]uint64)
					}
					e.InferIDs[name] = uint64(inference.inferredType.id)
				}
			}
		}
	}
	e.emit()
}

func (e typewakeEvent) outcome(kind string, result *Type) {
	if e.Step != 0 {
		e.Kind = kind
		e.Result = typewakeType(result, 0)
		if e.capture != nil && result != nil {
			e.ResultID = uint64(result.id)
		}
		e.emit()
	}
}

func (e typewakeEvent) emit() {
	if e.capture != nil {
		if len(e.capture.events) < typewakeMaxEvents {
			e.capture.events = append(e.capture.events, e.TypewakeEvent)
		} else {
			e.capture.omitted++
		}
		return
	}
	line, err := json.Marshal(e.TypewakeEvent, json.Deterministic(true), jsontext.EscapeForHTML(true), jsontext.EscapeForJS(true), jsontext.AllowInvalidUTF8(true))
	if err == nil {
		fmt.Fprintln(os.Stderr, string(line))
	}
}

// Reading a type for display must not force resolution or allocate new checker types.
func typewakeType(t *Type, depth int) string {
	if t == nil {
		return ""
	}
	if depth < 4 {
		switch data := t.data.(type) {
		case *IntrinsicType:
			return data.intrinsicName
		case *LiteralType:
			if s, ok := data.value.(string); ok {
				return strconv.Quote(s)
			}
			return data.String()
		}
		if t.IsTupleType() {
			ref := t.AsTypeReference()
			tuple := ref.target.AsTupleType()
			args := ref.resolvedTypeArguments
			if len(args) == len(tuple.elementInfos) && len(args) <= 8 {
				items := make([]string, len(args))
				for i, item := range args {
					items[i] = typewakeType(item, depth+1)
					switch tuple.elementInfos[i].flags {
					case ElementFlagsOptional:
						items[i] += "?"
					case ElementFlagsRest:
						items[i] = "..." + items[i] + "[]"
					case ElementFlagsVariadic:
						items[i] = "..." + items[i]
					}
				}
				prefix := ""
				if tuple.readonly {
					prefix = "readonly "
				}
				return prefix + "[" + strings.Join(items, ", ") + "]"
			}
		}
		if t.flags&TypeFlagsUnionOrIntersection != 0 {
			types := t.AsUnionOrIntersectionType().types
			if len(types) <= 8 {
				parts := make([]string, len(types))
				for i, part := range types {
					parts[i] = typewakeType(part, depth+1)
				}
				sep := " | "
				if t.flags&TypeFlagsIntersection != 0 {
					sep = " & "
				}
				return strings.Join(parts, sep)
			}
		}
		if t.flags&TypeFlagsTypeParameter != 0 && t.symbol != nil {
			return ast.SymbolName(t.symbol)
		}
	}
	return fmt.Sprintf("%s#%d", t.flags, t.id)
}

type TypewakeCovariantMerge struct {
	Rule   string `json:"rule"`
	Result string `json:"result"`
}

type TypewakeCandidateOrigin struct {
	Type     string `json:"type"`
	UnionArm string `json:"unionArm,omitempty"`
	Depth    int    `json:"depth"`
}

type TypewakeCallBinding struct {
	CovariantMerge          *TypewakeCovariantMerge   `json:"covariantMerge,omitempty"`
	Name                    string                    `json:"name"`
	Type                    string                    `json:"type"`
	Origin                  string                    `json:"origin,omitempty"`
	CovariantCandidates     []string                  `json:"covariantCandidates,omitempty"`
	ContravariantCandidates []string                  `json:"contravariantCandidates,omitempty"`
	CovariantOrigins        []TypewakeCandidateOrigin `json:"covariantOrigins,omitempty"`
	OmittedCandidates       int                       `json:"omittedCandidates,omitzero"`
}

type TypewakeRejectedArgument struct {
	Line     int                   `json:"line"`
	Column   int                   `json:"column"`
	Index    int                   `json:"index"`
	Argument string                `json:"argument"`
	Actual   string                `json:"actual"`
	Expected string                `json:"expected"`
	Relation string                `json:"relation,omitempty"`
	Bindings []TypewakeCallBinding `json:"bindings,omitempty"`
}

type TypewakeReturnCycle struct {
	Variable         string `json:"variable"`
	DeclaredType     string `json:"declaredType"`
	ReadLine         int    `json:"readLine"`
	ReadColumn       int    `json:"readColumn"`
	AssignmentLine   int    `json:"assignmentLine"`
	AssignmentColumn int    `json:"assignmentColumn"`
}

type TypewakeOverload struct {
	Signature string `json:"signature"`
	Relation  string `json:"relation"`
	File      string `json:"file,omitempty"`
	Line      int    `json:"line,omitzero"`
	Column    int    `json:"column,omitzero"`
}

type TypewakeCall struct {
	SelectedOverload    *TypewakeOverload          `json:"selectedOverload,omitempty"`
	ReturnCycle         *TypewakeReturnCycle       `json:"returnCycle,omitempty"`
	ContextualType      string                     `json:"contextualType,omitempty"`
	InferenceSource     string                     `json:"inferenceSource,omitempty"`
	ReturnType          string                     `json:"returnType"`
	Bindings            []TypewakeCallBinding      `json:"bindings,omitempty"`
	EnclosingReturn     string                     `json:"enclosingReturn,omitempty"`
	CandidateMismatches []TypewakeRejectedArgument `json:"candidateMismatches,omitempty"`
	Rejected            []TypewakeRejectedArgument `json:"rejected"`
}

type typewakeCallAttempt struct {
	bindings        []typewakeCallBinding
	inferenceSource *Type
}

type typewakeCovariantMerge struct {
	rule   string
	result *Type
}

type typewakeReturnRead struct {
	reference, assignment, call *ast.Node
	declared                    *Type
}

type typewakeCallCapture struct {
	selectedOverload           *Signature
	overloadRelation           *Relation
	enclosing                  *ast.Node
	readingReturn, returnCycle *typewakeReturnRead
	inferenceScope             *InferenceContext
	covariantMerges            map[*InferenceInfo]typewakeCovariantMerge
	covariantArms              map[*InferenceInfo]map[*Type]*Type
	node                       *ast.Node
	attempts                   map[*Signature]typewakeCallAttempt
	returnSources              map[*InferenceContext]*Type
	rejections                 []typewakeRejectedArgument
}

type typewakeCallBinding struct {
	covariantMerge           typewakeCovariantMerge
	name                     string
	value                    *Type
	origin                   string
	covariant, contravariant []*Type
	covarianceOrigins        []typewakeCandidateOrigin
	omitted                  int
}

type typewakeCandidateOrigin struct {
	arm   *Type
	depth int
}

func (capture *typewakeCallCapture) recordCovariantArm(info *InferenceInfo, candidate, arm *Type) {
	arms := capture.covariantArms[info]
	if arm == nil {
		delete(arms, candidate)
		return
	}
	if arms == nil {
		if capture.covariantArms == nil {
			capture.covariantArms = make(map[*InferenceInfo]map[*Type]*Type)
		}
		arms = make(map[*Type]*Type)
		capture.covariantArms[info] = arms
	}
	arms[candidate] = arm
}

type typewakeRejectedArgument struct {
	node             *ast.Node
	index            int
	actual, expected *Type
	phase            string
	bindings         []typewakeCallBinding
}

func (capture *typewakeCallCapture) bind(instance, candidate *Signature, inference *InferenceContext, args []*Type) {
	bindings := make([]typewakeCallBinding, len(candidate.typeParameters))
	for i, param := range candidate.typeParameters {
		binding := &bindings[i]
		binding.name = ast.SymbolName(param.symbol)
		binding.value = args[i]
		if inference == nil {
			if i < len(capture.node.TypeArguments()) {
				binding.origin = "explicit"
			}
		} else {
			info := inference.inferences[i]
			if hasInferenceCandidates(info) && info.priority&InferencePriorityReturnType != 0 {
				binding.origin = "contextual-return"
			}
			binding.covariantMerge = capture.covariantMerges[info]
			// Snapshot this attempt before the checker can reuse its candidate slices.
			const limit = 8
			binding.covariant = slices.Clone(info.candidates[:min(len(info.candidates), limit)])
			binding.contravariant = slices.Clone(info.contraCandidates[:min(len(info.contraCandidates), limit)])
			if arms := capture.covariantArms[info]; len(binding.covariant) > 1 && len(arms) > 0 {
				for _, candidate := range binding.covariant {
					if arms[candidate] != nil {
						binding.covarianceOrigins = make([]typewakeCandidateOrigin, len(binding.covariant))
						for j, retained := range binding.covariant {
							binding.covarianceOrigins[j] = typewakeCandidateOrigin{arms[retained], info.candidateDepths[j]}
						}
						break
					}
				}
			}
			binding.omitted = len(info.candidates) + len(info.contraCandidates) - len(binding.covariant) - len(binding.contravariant)
		}
	}
	capture.attempts[instance] = typewakeCallAttempt{bindings, capture.returnSources[inference]}
}

func (capture *typewakeCallCapture) reject(signature *Signature, node *ast.Node, index int, actual, expected *Type, phase string) {
	capture.rejections = append(capture.rejections, typewakeRejectedArgument{
		node: node, index: index, actual: actual, expected: expected, phase: phase, bindings: capture.attempts[signature].bindings,
	})
}

func (c *Checker) typewakeCallBindings(bindings []typewakeCallBinding) []TypewakeCallBinding {
	var result []TypewakeCallBinding
	for _, b := range bindings {
		binding := TypewakeCallBinding{Name: b.name, Type: c.TypeToString(b.value), Origin: b.origin, OmittedCandidates: b.omitted}
		if b.covariantMerge.result != nil {
			binding.CovariantMerge = &TypewakeCovariantMerge{Rule: b.covariantMerge.rule, Result: c.TypeToString(b.covariantMerge.result)}
		}
		for i, t := range b.covariant {
			candidate := c.TypeToString(t)
			binding.CovariantCandidates = append(binding.CovariantCandidates, candidate)
			if i < len(b.covarianceOrigins) {
				origin := b.covarianceOrigins[i]
				item := TypewakeCandidateOrigin{Type: candidate, Depth: origin.depth}
				if origin.arm != nil {
					item.UnionArm = c.TypeToString(origin.arm)
				}
				binding.CovariantOrigins = append(binding.CovariantOrigins, item)
			}
		}
		for _, t := range b.contravariant {
			binding.ContravariantCandidates = append(binding.ContravariantCandidates, c.TypeToString(t))
		}
		result = append(result, binding)
	}
	return result
}

func (c *Checker) typewakeUnionAssignedType(f *FlowState, flow *ast.FlowNode) *Type {
	capture := c.typewakeCall
	if capture == nil || f.reference.Parent == nil || !ast.IsReturnStatement(f.reference.Parent) ||
		flow.Node.Parent == nil || !ast.IsBinaryExpression(flow.Node.Parent) {
		return c.getInitialOrAssignedType(f, flow)
	}
	rhs := ast.SkipParentheses(flow.Node.Parent.AsBinaryExpression().Right)
	if rhs == nil || capture.node != nil && rhs != capture.node ||
		!ast.IsCallExpression(rhs) && !ast.IsNewExpression(rhs) {
		return c.getInitialOrAssignedType(f, flow)
	}

	prior := capture.readingReturn
	capture.readingReturn = &typewakeReturnRead{f.reference, flow.Node, rhs, f.declaredType}
	defer func() { capture.readingReturn = prior }()
	return c.getInitialOrAssignedType(f, flow)
}

func (c *Checker) TypewakeCheckCall(ctx context.Context, node *ast.Node) (TypewakeCall, *ast.Node, *ast.Node, []*ast.Diagnostic) {
	call, enclosing := node, node
	if ast.IsFunctionLike(node) {
		call = nil
	} else {
		enclosing = node.Parent
		for enclosing != nil && !ast.IsFunctionLike(enclosing) {
			enclosing = enclosing.Parent
		}
	}
	file := ast.GetSourceFileOfNode(node)
	var diagnostics []*ast.Diagnostic
	capture := &typewakeCallCapture{
		node:            call,
		enclosing:       enclosing,
		attempts:        make(map[*Signature]typewakeCallAttempt),
		returnSources:   make(map[*InferenceContext]*Type),
		covariantMerges: make(map[*InferenceInfo]typewakeCovariantMerge),
	}
	func() {
		c.typewakeCall = capture
		defer func() { c.typewakeCall = nil }()
		// A type query can resolve this call in a different order than a normal check.
		diagnostics = c.GetDiagnostics(ctx, file)
	}()

	if call == nil {
		if capture.returnCycle == nil {
			return TypewakeCall{}, nil, enclosing, diagnostics
		}
		call = capture.returnCycle.call
	}

	out := TypewakeCall{Rejected: make([]TypewakeRejectedArgument, 0, len(capture.rejections))}
	selected := c.getResolvedSignature(call, nil, CheckModeNormal)
	out.ReturnType = c.TypeToString(c.getReturnTypeOfSignature(selected))
	if selected != nil && selected == capture.selectedOverload {
		relation := "subtype"
		if capture.overloadRelation == c.assignableRelation {
			relation = "assignable"
		}
		overload := &TypewakeOverload{Signature: c.signatureToString(selected), Relation: relation}
		if declaration := selected.Declaration(); declaration != nil {
			if source := ast.GetSourceFileOfNode(declaration); source != nil {
				line, column := scanner.GetECMALineAndUTF16CharacterOfPosition(source, scanner.GetTokenPosOfNode(declaration, source, false))
				overload.File, overload.Line, overload.Column = source.FileName(), line+1, int(column)+1
			}
		}
		out.SelectedOverload = overload
	}
	if contextual := c.getContextualType(call, ContextFlagsNone); contextual != nil {
		out.ContextualType = c.TypeToString(contextual)
	}
	attempt := capture.attempts[selected]
	if attempt.inferenceSource != nil {
		out.InferenceSource = c.TypeToString(attempt.inferenceSource)
	}
	out.Bindings = c.typewakeCallBindings(attempt.bindings)

	if cycle := capture.returnCycle; cycle != nil {
		readLine, readColumn := scanner.GetECMALineAndUTF16CharacterOfPosition(file, scanner.GetTokenPosOfNode(cycle.reference, file, false))
		assignmentLine, assignmentColumn := scanner.GetECMALineAndUTF16CharacterOfPosition(file, scanner.GetTokenPosOfNode(cycle.assignment, file, false))
		out.ReturnCycle = &TypewakeReturnCycle{
			Variable: scanner.GetTextOfNode(cycle.reference), DeclaredType: c.TypeToString(cycle.declared),
			ReadLine: readLine + 1, ReadColumn: int(readColumn) + 1,
			AssignmentLine: assignmentLine + 1, AssignmentColumn: int(assignmentColumn) + 1,
		}
	}
	if enclosing != nil {
		out.EnclosingReturn = c.TypeToString(c.getReturnTypeOfSignature(c.getSignatureFromDeclaration(enclosing)))
	}

	for _, item := range capture.rejections {
		line, column := scanner.GetECMALineAndUTF16CharacterOfPosition(file, scanner.GetTokenPosOfNode(item.node, file, false))
		rejected := TypewakeRejectedArgument{
			Line: line + 1, Column: int(column) + 1, Index: item.index + 1, Argument: scanner.GetTextOfNode(item.node),
			Actual: c.TypeToString(item.actual), Expected: c.TypeToString(item.expected), Relation: item.phase,
		}
		rejected.Bindings = c.typewakeCallBindings(item.bindings)
		if item.phase != "" {
			out.CandidateMismatches = append(out.CandidateMismatches, rejected)
		} else {
			out.Rejected = append(out.Rejected, rejected)
		}
	}
	return out, call, enclosing, diagnostics
}

func (c *Checker) TypewakeCalleeInitializer(call *ast.Node) *ast.Node {
	if !ast.IsCallExpression(call) || ast.IsInJSFile(call) {
		return nil
	}
	callee := ast.SkipParentheses(call.Expression())
	if !ast.IsIdentifier(callee) {
		return nil
	}
	symbol := c.getResolvedSymbolOrNil(callee)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return nil
	}
	decl := symbol.ValueDeclaration
	if !ast.IsVariableDeclaration(decl) || decl.Type() != nil || decl.Initializer() == nil ||
		c.getCombinedNodeFlagsCached(decl)&ast.NodeFlagsConst == 0 ||
		ast.GetSourceFileOfNode(decl) != ast.GetSourceFileOfNode(call) {
		return nil
	}
	init := ast.SkipParentheses(decl.Initializer())
	if ast.IsCallExpression(init) {
		return init
	}
	return nil
}
