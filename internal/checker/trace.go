package checker

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/microsoft/typescript-go/internal/ast"
)

var typewakeFile = os.Getenv("TYPEWAKE_FILE")
var typewakeSequence atomic.Uint64

type typewakeEvent struct {
	Step    uint64            `json:"step"`
	Kind    string            `json:"kind"`
	File    string            `json:"file,omitempty"`
	Line    int               `json:"line,omitempty"`
	Check   string            `json:"check,omitempty"`
	Extends string            `json:"extends,omitempty"`
	Infer   map[string]string `json:"infer,omitempty"`
	Result  string            `json:"result,omitempty"`
}

func typewakeStart(root *ConditionalRoot) typewakeEvent {
	if typewakeFile == "" {
		return typewakeEvent{}
	}
	node := root.node.CheckType
	file := ast.GetSourceFileOfNode(node)
	if file == nil || filepath.Base(file.FileName()) != typewakeFile {
		return typewakeEvent{}
	}
	text := file.Text()
	line := strings.Count(text[:node.Pos()], "\n") + 1
	return typewakeEvent{Step: typewakeSequence.Add(1), File: typewakeFile, Line: line}
}

func (e typewakeEvent) decision(kind string, check, extends *Type, ctx *InferenceContext) {
	if e.Step == 0 {
		return
	}
	e.Kind = kind
	e.Check = typewakeType(check, 0)
	e.Extends = typewakeType(extends, 0)
	if ctx != nil {
		for _, inference := range ctx.inferences {
			if inference.inferredType != nil {
				if e.Infer == nil {
					e.Infer = make(map[string]string)
				}
				e.Infer[ast.SymbolName(inference.typeParameter.symbol)] = typewakeType(inference.inferredType, 0)
			}
		}
	}
	e.emit()
}

func (e typewakeEvent) outcome(kind string, result *Type) {
	if e.Step != 0 {
		e.Kind = kind
		e.Result = typewakeType(result, 0)
		e.emit()
	}
}

func (e typewakeEvent) emit() {
	line, err := json.Marshal(e)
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
