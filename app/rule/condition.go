package rule

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/Divyakumar3123/alert-engine/app/market"
)

// Condition is a node of a rule's tree: a group of conditions or one comparison.
type Condition interface {
	// Bind gives every operand its place in a frame and returns the function that checks the condition. Live rules, daily
	// rules and backtests all use it, so a rule means the same everywhere.
	Bind(slot func(Operand) int) Check
	// String writes the condition the way a person would say it.
	String() string

	visit(each func(Operand))
}

// Check tells whether a condition is true, given the values one step ago and now. It keeps nothing between calls.
type Check func(before, now Frame) bool

// Operands lists what a condition reads, each once, leaving out constants.
func Operands(c Condition) []Operand {
	var list []Operand
	seen := map[string]bool{}
	c.visit(func(o Operand) {
		if _, constant := o.(Constant); constant || seen[o.Key()] {
			return
		}
		seen[o.Key()] = true
		list = append(list, o)
	})
	return list
}

// InOrder is the place of an operand in a list, for conditions whose frames follow that list.
func InOrder[O Operand](operands []O) func(Operand) int {
	return func(wanted Operand) int {
		return slices.IndexFunc(operands, func(o O) bool { return o.Key() == wanted.Key() })
	}
}

// DailyOperands lists what a condition reads on daily candles. A condition with an operand that moves during the day cannot be
// checked on them, and the error names that operand.
func DailyOperands(c Condition) ([]DailyOperand, error) {
	var list []DailyOperand
	for _, operand := range Operands(c) {
		daily, ok := operand.(DailyOperand)
		if !ok {
			return nil, path("condition").errorf("%s moves during the day and cannot be checked on daily candles; use the interval %s", operand.Key(), market.Day)
		}
		list = append(list, daily)
	}
	return list, nil
}

func parseCondition(raw json.RawMessage, at path) (Condition, error) {
	if isNull(raw) {
		return nil, at.errorf("is required: %s", conditionShape)
	}
	parts, err := at.object(raw)
	if err != nil {
		return nil, err
	}
	for name := range parts {
		if name != "all" && name != "any" && name != "left" && name != "op" && name != "right" {
			return nil, at.key(name).errorf("is not known; a condition is %s", conditionShape)
		}
	}
	_, all := parts["all"]
	_, any := parts["any"]
	switch {
	case (all || any) && len(parts) > 1:
		return nil, at.errorf("mixes several conditions in one object; a condition is %s", conditionShape)
	case all:
		return parseGroup(parts["all"], false, at.key("all"))
	case any:
		return parseGroup(parts["any"], true, at.key("any"))
	default:
		return parseComparison(parts, at)
	}
}

const conditionShape = `{"all": [...]}, {"any": [...]} or {"left": ..., "op": ..., "right": ...}`

// group is true when all of its parts are, or when any of them is.
type group struct {
	any   bool
	parts []Condition
}

func parseGroup(raw json.RawMessage, any bool, at path) (Condition, error) {
	var list []json.RawMessage
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, at.errorf("must be a list of conditions, got %s", short(raw))
	}
	if len(list) == 0 {
		return nil, at.errorf("must hold at least one condition")
	}
	g := group{any: any, parts: make([]Condition, len(list))}
	for i, part := range list {
		condition, err := parseCondition(part, at.index(i))
		if err != nil {
			return nil, err
		}
		g.parts[i] = condition
	}
	return g, nil
}

func (g group) Bind(slot func(Operand) int) Check {
	checks := make([]Check, len(g.parts))
	for i, part := range g.parts {
		checks[i] = part.Bind(slot)
	}
	return func(before, now Frame) bool {
		for _, check := range checks {
			if check(before, now) == g.any {
				return g.any // one true part settles "any", one false part settles "all"
			}
		}
		return !g.any
	}
}

func (g group) String() string {
	texts := make([]string, len(g.parts))
	for i, part := range g.parts {
		texts[i] = part.String()
		if _, nested := part.(group); nested {
			texts[i] = "(" + texts[i] + ")"
		}
	}
	if g.any {
		return strings.Join(texts, " or ")
	}
	return strings.Join(texts, " and ")
}

func (g group) visit(each func(Operand)) {
	for _, part := range g.parts {
		part.visit(each)
	}
}

// comparison is left, operator, right.
type comparison struct {
	left  Operand
	op    operator
	right Operand
}

func parseComparison(parts map[string]json.RawMessage, at path) (Condition, error) {
	left, err := parseOperand(parts["left"], at.key("left"))
	if err != nil {
		return nil, err
	}
	if isNull(parts["op"]) {
		return nil, at.key("op").errorf("is required: one of %s", operatorNames())
	}
	name, err := at.key("op").text(parts["op"])
	if err != nil {
		return nil, err
	}
	op, ok := findOperator(name)
	if !ok {
		return nil, at.key("op").errorf("%q is not an operator; use one of %s", name, operatorNames())
	}
	right, err := parseOperand(parts["right"], at.key("right"))
	if err != nil {
		return nil, err
	}
	return comparison{left: left, op: op, right: right}, nil
}

func (c comparison) Bind(slot func(Operand) int) Check {
	left, right, test := reader(c.left, slot), reader(c.right, slot), c.op.test
	return func(before, now Frame) bool {
		return test(sides{left(before), right(before)}, sides{left(now), right(now)})
	}
}

// reader returns the function that takes one operand's value out of a frame.
func reader(o Operand, slot func(Operand) int) func(Frame) Value {
	if constant, ok := o.(Constant); ok {
		value := Known(float64(constant))
		return func(Frame) Value { return value }
	}
	place := slot(o)
	return func(f Frame) Value { return f.at(place) }
}

func (c comparison) String() string {
	return c.left.Key() + " " + c.op.name + " " + c.right.Key()
}

func (c comparison) visit(each func(Operand)) {
	each(c.left)
	each(c.right)
}
