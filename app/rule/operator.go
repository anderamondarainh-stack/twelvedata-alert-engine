package rule

// Operator compares the two sides of a comparison. prev holds both sides as
// they were on the previous tick or candle; prev.OK is false when there is no
// previous value, in which case a crossing cannot have happened.
type Operator func(prev Pair, l, r float64) bool

// operators is the single place an operator is declared.
var operators = map[string]Operator{
	"gt":  func(_ Pair, l, r float64) bool { return l > r },
	"gte": func(_ Pair, l, r float64) bool { return l >= r },
	"lt":  func(_ Pair, l, r float64) bool { return l < r },
	"lte": func(_ Pair, l, r float64) bool { return l <= r },
	"crosses_above": func(p Pair, l, r float64) bool {
		return p.OK && p.L <= p.R && l > r
	},
	"crosses_below": func(p Pair, l, r float64) bool {
		return p.OK && p.L >= p.R && l < r
	},
}

func operatorNames() string { return sortedKeys(operators) }

// OperatorNames lists the supported operators, for the API description.
func OperatorNames() string { return operatorNames() }
