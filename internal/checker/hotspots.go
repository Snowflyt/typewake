package checker

import (
	"cmp"
	"slices"
	"strings"

	"github.com/microsoft/TypeScript/tsc/internal/ast"
	"github.com/microsoft/TypeScript/tsc/internal/scanner"
)

type costSite struct {
	node  *ast.Node
	label string
}

type costCounts struct{ self, inclusive uint64 }

type costFrame struct {
	parent          *costFrame
	start, children uint32
}

func (c *Checker) startCost(frame *costFrame) {
	frame.parent, frame.start = c.costScope, c.TotalInstantiationCount
	c.costScope = frame
}

// A row owns only the work its recorded children did not already count.
func (c *Checker) finishCost(frame *costFrame, node *ast.Node, label string) {
	total := c.TotalInstantiationCount - frame.start
	c.costScope = frame.parent
	if frame.parent != nil {
		frame.parent.children += total
	}
	if total == 0 {
		return
	}
	if c.costSites == nil {
		c.costSites = make(map[costSite]costCounts)
	}
	site := costSite{node, label}
	counts := c.costSites[site]
	counts.self += uint64(total - frame.children)
	counts.inclusive += uint64(total)
	c.costSites[site] = counts
}

type TypewakeHotspot struct {
	Node            *ast.Node
	File            string
	Line, Column    int
	Kind, Text      string
	Self, Inclusive uint64
}

func (c *Checker) TypewakeHotspots(check func()) (owned uint64, top []TypewakeHotspot) {
	c.costCapture = true
	defer func() { c.costCapture = false; c.costSites = nil }()
	check()
	type row struct {
		site   costSite
		file   string
		counts costCounts
	}
	rows := make([]row, 0, len(c.costSites))
	for site, counts := range c.costSites {
		owned += counts.self
		if counts.self != 0 {
			rows = append(rows, row{site, string(ast.GetSourceFileOfNode(site.node).FileName()), counts})
		}
	}
	slices.SortFunc(rows, func(a, b row) int {
		return cmp.Or(cmp.Compare(b.counts.self, a.counts.self), cmp.Compare(a.file, b.file), cmp.Compare(a.site.node.Pos(), b.site.node.Pos()), cmp.Compare(a.site.node.End(), b.site.node.End()), cmp.Compare(a.site.label, b.site.label))
	})
	for _, row := range rows[:min(8, len(rows))] {
		node := row.site.node
		file := ast.GetSourceFileOfNode(node)
		start := scanner.GetTokenPosOfNode(node, file, false)
		line, col := scanner.GetECMALineAndUTF16CharacterOfPosition(file, start)
		s := strings.Join(strings.Fields(file.Text()[start:node.End()]), " ")
		if runes := []rune(s); len(runes) > 80 {
			s = string(runes[:79]) + "…"
		}
		top = append(top, TypewakeHotspot{node, row.file, line + 1, int(col) + 1, row.site.label, s, row.counts.self, row.counts.inclusive})
	}
	return owned, top
}
