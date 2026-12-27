package imports

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/vicolby/june/internal/pathglob"
)

// CyclesKind is the value of the kind key that makes a rule document a cycles rule.
const CyclesKind = "cycles"

// CycleKeys are the top-level keys of a cycles rule document. The first six are shared with ordinary rules.
var CycleKeys = []string{"id", "kind", "severity", "message", "note", "url", "among", "ignores", "skip"}

// CycleRule is a parsed cycles rule: a graph rule that finds the import statements lying on an import cycle. Its zero
// value is not usable; get one from ParseCycles.
type CycleRule struct {
	// units are the nodes of the graph, one per matching directory, when the rule has an among. Without it each file is a node.
	units    pattern
	hasUnits bool
	ignores  [][]string
	skip     map[string]bool
}

// ParseCycles reads the keys of a cycles rule document. The shared keys (id, severity, message, note, url) are the caller's.
func ParseCycles(raw []byte) (*CycleRule, *Error) {
	var doc document
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, &Error{"is not a valid cycles rule", "keep one YAML mapping with the keys " + strings.Join(CycleKeys, ", ")}
	}
	var foreign []string
	for _, k := range []struct {
		name string
		node yaml.Node
	}{{"from", doc.From}, {"forbid", doc.Forbid}, {"allow", doc.Allow}, {"match", doc.Match}, {"public", doc.Public}} {
		if k.node.Kind != 0 {
			foreign = append(foreign, k.name)
		}
	}
	if len(foreign) > 0 {
		return nil, ForeignToCyclesError(foreign)
	}
	r := &CycleRule{}
	if doc.Among.Kind != 0 {
		text, ok := scalar(doc.Among)
		if !ok || strings.TrimSpace(text) == "" {
			return nil, &Error{"has an among that is not one directory path", "set among to a repository-root directory path such as app/{module}/, or remove it for one node per file"}
		}
		var bad *Error
		if r.units, bad = parseUnit("among", text); bad != nil {
			return nil, bad
		}
		r.hasUnits = true
		if !slices.ContainsFunc(r.units.segs, func(s segment) bool { return s.capture != "" }) {
			return nil, &Error{fmt.Sprintf("has an among %q without a {name} capture, so every file is one node and no cycle can exist", text),
				"capture the unit in a whole segment, such as among: app/{module}/, or remove among for one node per file"}
		}
	}
	var bad *Error
	if r.ignores, r.skip, bad = parseScope(doc); bad != nil {
		return nil, bad
	}
	return r, nil
}

// foreignToCycles are the keys of an imports rule that a cycles rule does not read.
var foreignToCycles = []string{"from", "forbid", "allow", "match", "public"}

// ForeignToCycles are the keys among keys that belong to an imports rule and that a cycles rule refuses by name.
func ForeignToCycles(keys []string) []string {
	var out []string
	for _, k := range keys {
		if slices.Contains(foreignToCycles, k) {
			out = append(out, k)
		}
	}
	return out
}

// ForeignToCyclesError is the refusal of a cycles rule that has keys of an imports rule.
func ForeignToCyclesError(keys []string) *Error {
	return &Error{"has " + quoteAll(keys) + ", which a cycles rule does not read: they belong to kind: " + Kind,
		"remove " + joinWords(keys) + "; a cycles rule judges the whole import graph and reads only " + strings.Join(CycleKeys, ", ")}
}

func quoteAll(words []string) string {
	q := make([]string, len(words))
	for i, w := range words {
		q[i] = fmt.Sprintf("%q", w)
	}
	return joinWords(q)
}

// Ignored reports whether an ignores entry spares the file: an edge is not judged when its importer or its target is ignored.
// file is a slash-separated path relative to the repository root.
func (r *CycleRule) Ignored(file string) bool {
	return pathglob.MatchesAnyPrefix(r.ignores, strings.Split(file, "/"))
}

// Skips reports whether the rule leaves the statement out because of its skip key.
func (r *CycleRule) Skips(st Statement) bool {
	return r.skip[SkipTypeChecking] && st.TypeChecking || r.skip[SkipFunctionLocal] && st.Local || r.skip[SkipConditional] && st.Conditional
}

// Node is the node of the graph that holds the file: the file itself, or without among its unit directory, as in
// app/orders. A file outside every unit is no node, so it has no edges.
func (r *CycleRule) Node(file string) (string, bool) {
	if !r.hasUnits {
		return file, true
	}
	segs := strings.Split(file, "/")
	n := len(r.units.segs)
	if len(segs) <= n {
		return "", false
	}
	if _, ok := matchSegments(r.units.segs, segs[:n], map[string]string{}, true); !ok {
		return "", false
	}
	return strings.Join(segs[:n], "/"), true
}

// Link is an import statement and the files it resolves to: the edges it contributes to the graph.
type Link struct {
	Statement Statement
	Targets   []string
}

// edges are the pairs of nodes the link connects under the rule, sorted and without repeats. A statement that is skipped
// or whose importer is ignored has none, and neither has a target that is ignored, the importer itself or in the same node.
func (r *CycleRule) edges(st Statement, targets []string) (from string, to []string) {
	if r.Ignored(st.File) || r.Skips(st) {
		return "", nil
	}
	from, ok := r.Node(st.File)
	if !ok {
		return "", nil
	}
	for _, t := range targets {
		if t == st.File || r.Ignored(t) {
			continue
		}
		if node, ok := r.Node(t); ok && node != from {
			to = append(to, node)
		}
	}
	sort.Strings(to)
	return from, slices.Compact(to)
}

// Graph is the import graph of the repository under one cycles rule, with its strongly connected components.
type Graph struct {
	rule *CycleRule
	id   map[string]int // node name to index
	name []string
	out  [][]int // successors, sorted by name
	comp []int   // strongly connected component of each node
}

// Graph builds the import graph of the links and finds its strongly connected components with Tarjan's algorithm.
func (r *CycleRule) Graph(links []Link) *Graph {
	g := &Graph{rule: r, id: map[string]int{}}
	node := func(name string) int {
		i, ok := g.id[name]
		if !ok {
			i = len(g.name)
			g.id[name] = i
			g.name = append(g.name, name)
			g.out = append(g.out, nil)
		}
		return i
	}
	for _, l := range links {
		from, to := r.edges(l.Statement, l.Targets)
		if len(to) == 0 {
			continue
		}
		a := node(from)
		for _, t := range to {
			g.out[a] = append(g.out[a], node(t))
		}
	}
	for i := range g.out {
		slices.SortFunc(g.out[i], func(a, b int) int { return strings.Compare(g.name[a], g.name[b]) })
		g.out[i] = slices.Compact(g.out[i])
	}
	g.components()
	return g
}

// components labels each node with its strongly connected component. It is Tarjan's algorithm without recursion, so a long chain of imports cannot exhaust the stack.
func (g *Graph) components() {
	n := len(g.name)
	g.comp = make([]int, n)
	index := make([]int, n) // visit order from 1, 0 for not visited
	low := make([]int, n)
	onStack := make([]bool, n)
	var stack []int
	type frame struct{ node, next int }
	next, comps := 1, 0
	for root := range n {
		if index[root] != 0 {
			continue
		}
		work := []frame{{root, 0}}
		index[root], low[root] = next, next
		next++
		stack = append(stack, root)
		onStack[root] = true
		for len(work) > 0 {
			f := &work[len(work)-1]
			if f.next < len(g.out[f.node]) {
				w := g.out[f.node][f.next]
				f.next++
				switch {
				case index[w] == 0:
					index[w], low[w] = next, next
					next++
					stack = append(stack, w)
					onStack[w] = true
					work = append(work, frame{w, 0})
				case onStack[w]:
					low[f.node] = min(low[f.node], index[w])
				}
				continue
			}
			v := f.node
			work = work[:len(work)-1]
			if len(work) > 0 {
				parent := work[len(work)-1].node
				low[parent] = min(low[parent], low[v])
			}
			if low[v] == index[v] {
				for {
					w := stack[len(stack)-1]
					stack = stack[:len(stack)-1]
					onStack[w] = false
					g.comp[w] = comps
					if w == v {
						break
					}
				}
				comps++
			}
		}
	}
}

// Cycles are the import cycles that the statement's edges lie on, each as the nodes in order from the importer back to
// it, such as "app/payments -> app/orders -> app/payments": one per edge on a cycle, the shortest way back from its target,
// without repeats. A statement none of whose edges lies on a cycle has none. targets are the files the statement
// resolves to; the graph need not have been built from the statement.
func (g *Graph) Cycles(st Statement, targets []string) []string {
	from, to := g.cycleEdges(st, targets)
	a := g.id[from]
	var out []string
	for _, t := range to {
		b := g.id[t]
		path := g.way(b, a)
		names := make([]string, 0, len(path)+1)
		names = append(names, g.name[a])
		for _, i := range path {
			names = append(names, g.name[i])
		}
		text := strings.Join(names, " -> ")
		if !slices.Contains(out, text) {
			out = append(out, text)
		}
	}
	return out
}

func (g *Graph) HasCycle(st Statement, targets []string) bool {
	_, to := g.cycleEdges(st, targets)
	return len(to) > 0
}

func (g *Graph) cycleEdges(st Statement, targets []string) (string, []string) {
	from, to := g.rule.edges(st, targets)
	a, ok := g.id[from]
	if !ok {
		return from, nil
	}
	to = slices.DeleteFunc(to, func(t string) bool {
		b, ok := g.id[t]
		return !ok || g.comp[a] != g.comp[b]
	})
	return from, to
}

// way is the shortest path from one node to another inside their component, both ends included, found by a breadth-first
// search that visits successors in name order, so the answer is the same every time.
func (g *Graph) way(from, to int) []int {
	prev := map[int]int{from: -1}
	queue := []int{from}
	for len(queue) > 0 {
		v := queue[0]
		queue = queue[1:]
		if v == to {
			var path []int
			for ; v != -1; v = prev[v] {
				path = append(path, v)
			}
			slices.Reverse(path)
			return path
		}
		for _, w := range g.out[v] {
			if _, seen := prev[w]; !seen && g.comp[w] == g.comp[from] {
				prev[w] = v
				queue = append(queue, w)
			}
		}
	}
	return nil
}
