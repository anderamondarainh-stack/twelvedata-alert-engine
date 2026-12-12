package rule

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"tdalert/app/market"
)

// Limits that keep one rule from being an unbounded amount of work per tick.
const (
	maxDepth  = 32
	maxLeaves = 256
)

// Snapshot is what a condition can read at one instant for one symbol. The
// stream engine, the daily evaluator and the test oracle each provide one.
// A false second result means "no value": every comparison with it is false.
type Snapshot interface {
	Price() (float64, bool)
	Indicator(spec market.IndicatorSpec) (float64, bool)
	Field(path string) (float64, bool)
}

// Pair is the previous value of both sides of one comparison.
type Pair struct {
	L, R float64
	OK   bool
}

// State is everything a rule remembers for one symbol: whether its condition
// was true on the last evaluation, and the previous operands of each
// comparison (crossings need them).
type State struct {
	Truth bool   `json:"truth"`
	Prev  []Pair `json:"prev,omitempty"`
}

// Needs is the market data a condition depends on.
type Needs struct {
	Stream []market.IndicatorSpec // indicators on stream intervals
	Daily  []market.IndicatorSpec // indicators on daily candles
	Fields []string               // fundamentals paths
}

// node is a compiled condition tree.
type node interface {
	eval(s Snapshot, st *State) bool
	collect(s Snapshot, into map[string]float64)
}

type group struct {
	all  bool
	kids []node
}

// eval visits every child even when the result is already known: each
// comparison must record its operands so the next crossing has a "previous".
func (g *group) eval(s Snapshot, st *State) bool {
	res := g.all
	for _, k := range g.kids {
		v := k.eval(s, st)
		if g.all {
			res = res && v
		} else {
			res = res || v
		}
	}
	return res
}

func (g *group) collect(s Snapshot, into map[string]float64) {
	for _, k := range g.kids {
		k.collect(s, into)
	}
}

type comparison struct {
	idx         int
	left, right Operand
	op          Operator
}

func (c *comparison) eval(s Snapshot, st *State) bool {
	l, lok := c.left.Value(s)
	r, rok := c.right.Value(s)
	ok := lok && rok
	res := ok && c.op(st.Prev[c.idx], l, r)
	st.Prev[c.idx] = Pair{L: l, R: r, OK: ok}
	return res
}

func (c *comparison) collect(s Snapshot, into map[string]float64) {
	for _, o := range []Operand{c.left, c.right} {
		if _, isConstant := o.(constant); isConstant {
			continue // constants are in the rule; several would collide on one key
		}
		if v, ok := o.Value(s); ok {
			into[o.Label()] = v
		}
	}
}

// Compiled is a validated condition ready to evaluate.
type Compiled struct {
	root   node
	leaves int
	Needs  Needs
}

// NewState returns the state of a rule that has never been evaluated.
func (c *Compiled) NewState() *State { return &State{Prev: make([]Pair, c.leaves)} }

// Fit makes a restored state usable with this condition.
func (c *Compiled) Fit(st *State) *State {
	if st == nil || len(st.Prev) != c.leaves {
		fresh := c.NewState()
		if st != nil {
			fresh.Truth = st.Truth
		}
		return fresh
	}
	return st
}

// Evaluate checks the condition and reports whether the rule fires: it fires
// when the condition becomes true, and again only after it has been false.
func (c *Compiled) Evaluate(s Snapshot, st *State) (fired, changed bool) {
	truth := c.root.eval(s, st)
	changed = truth != st.Truth
	st.Truth = truth
	return truth && changed, changed
}

// Values returns the operand values of the current snapshot, for the alert.
func (c *Compiled) Values(s Snapshot) map[string]float64 {
	out := make(map[string]float64, 2*c.leaves)
	c.root.collect(s, out)
	return out
}

type compiler struct {
	leaves int
	needs  Needs
}

// Compile parses and validates a condition. Errors name the JSON path that
// has to be fixed.
func Compile(raw json.RawMessage) (*Compiled, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, fmt.Errorf(`condition: required; use {"left": ..., "op": ..., "right": ...}, {"all": [...]} or {"any": [...]}`)
	}
	c := &compiler{}
	root, err := c.node(raw, "condition", 0)
	if err != nil {
		return nil, err
	}
	if len(c.needs.Stream) > 0 && (len(c.needs.Daily) > 0 || len(c.needs.Fields) > 0) {
		return nil, fmt.Errorf("condition: mixes stream intervals (%s) with daily data (%s indicators or fundamentals); "+
			"a rule is evaluated on one clock, so split it into a stream rule and a daily rule",
			c.needs.Stream[0].Interval, market.Daily)
	}
	return &Compiled{root: root, leaves: c.leaves, Needs: c.needs}, nil
}

func (c *compiler) node(raw json.RawMessage, path string, depth int) (node, error) {
	if depth > maxDepth {
		return nil, fmt.Errorf("%s: nested deeper than %d levels", path, maxDepth)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, fmt.Errorf(`%s: must be an object: {"left": ..., "op": ..., "right": ...}, {"all": [...]} or {"any": [...]}`, path)
	}
	for _, kind := range []string{"all", "any"} {
		kidsRaw, ok := obj[kind]
		if !ok {
			continue
		}
		if len(obj) != 1 {
			return nil, fmt.Errorf("%s: %q must be the only key of its object, found also %s", path, kind, otherKeys(obj, kind))
		}
		var kids []json.RawMessage
		if err := json.Unmarshal(kidsRaw, &kids); err != nil {
			return nil, fmt.Errorf("%s.%s: must be an array of conditions", path, kind)
		}
		if len(kids) == 0 {
			return nil, fmt.Errorf("%s.%s: must contain at least one condition", path, kind)
		}
		g := &group{all: kind == "all"}
		for i, k := range kids {
			n, err := c.node(k, fmt.Sprintf("%s.%s[%d]", path, kind, i), depth+1)
			if err != nil {
				return nil, err
			}
			g.kids = append(g.kids, n)
		}
		return g, nil
	}
	for k := range obj {
		if k != "left" && k != "op" && k != "right" {
			return nil, fmt.Errorf(`%s: unknown key %q; a comparison has "left", "op" and "right", a group has "all" or "any"`, path, k)
		}
	}
	for _, k := range []string{"left", "op", "right"} {
		if _, ok := obj[k]; !ok {
			return nil, fmt.Errorf("%s.%s: required", path, k)
		}
	}
	var opName string
	if err := json.Unmarshal(obj["op"], &opName); err != nil {
		return nil, fmt.Errorf("%s.op: must be a string, one of: %s", path, operatorNames())
	}
	op, ok := operators[opName]
	if !ok {
		return nil, fmt.Errorf("%s.op: unknown operator %q; use one of: %s", path, opName, operatorNames())
	}
	left, err := c.operand(obj["left"], path+".left")
	if err != nil {
		return nil, err
	}
	right, err := c.operand(obj["right"], path+".right")
	if err != nil {
		return nil, err
	}
	if c.leaves >= maxLeaves {
		return nil, fmt.Errorf("%s: more than %d comparisons in one rule", path, maxLeaves)
	}
	cmp := &comparison{idx: c.leaves, left: left, right: right, op: op}
	c.leaves++
	return cmp, nil
}

func (c *compiler) operand(raw json.RawMessage, path string) (Operand, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || len(obj) != 1 {
		return nil, fmt.Errorf("%s: must be an object with exactly one of: %s", path, operandNames())
	}
	for kind, body := range obj {
		parse, ok := operands[kind]
		if !ok {
			return nil, fmt.Errorf("%s: unknown operand %q; use one of: %s", path, kind, operandNames())
		}
		return parse(body, path+"."+kind, &c.needs)
	}
	return nil, nil // unreachable: len(obj) == 1
}

func otherKeys(obj map[string]json.RawMessage, except string) string {
	var keys []string
	for k := range obj {
		if k != except {
			keys = append(keys, fmt.Sprintf("%q", k))
		}
	}
	sort.Strings(keys)
	return strings.Join(keys, ", ")
}

func sortedKeys[V any](m map[string]V) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.Join(keys, ", ")
}
