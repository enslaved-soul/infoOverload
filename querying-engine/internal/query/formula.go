package query

import (
	"strconv"
	"strings"
	"unicode"
)

// A tiny arithmetic language for trends formulas: metric letters (A..E), numbers, + - * / and parentheses.
// It is evaluated in Go on the query results, so nothing from the formula ever reaches SQL.

type formula struct{ root node }

type node interface{ eval(v []float64) float64 }

type num float64
type ref int
type neg struct{ x node }
type bin struct {
	op   byte
	l, r node
}

func (n num) eval([]float64) float64   { return float64(n) }
func (r ref) eval(v []float64) float64 { return v[r] }
func (n neg) eval(v []float64) float64 { return -n.x.eval(v) }
func (b bin) eval(v []float64) float64 {
	l, r := b.l.eval(v), b.r.eval(v)
	switch b.op {
	case '+':
		return l + r
	case '-':
		return l - r
	case '*':
		return l * r
	default:
		return l / r // ±Inf/NaN on zero; the caller cleans it
	}
}

func (f *formula) eval(v []float64) float64 { return f.root.eval(v) }

type parser struct {
	s       string
	pos     int
	metrics int
}

func parseFormula(s string, metrics int) (*formula, error) {
	if len(s) > 200 {
		return nil, invalid("formula too long")
	}
	p := &parser{s: strings.ToUpper(s), metrics: metrics}
	n, err := p.expr()
	if err != nil {
		return nil, err
	}
	p.space()
	if p.pos != len(p.s) {
		return nil, invalid("formula: unexpected %q", p.s[p.pos:])
	}
	return &formula{root: n}, nil
}

func (p *parser) space() {
	for p.pos < len(p.s) && p.s[p.pos] == ' ' {
		p.pos++
	}
}

// expr := term (('+'|'-') term)*
func (p *parser) expr() (node, error) {
	l, err := p.term()
	if err != nil {
		return nil, err
	}
	for {
		p.space()
		if p.pos >= len(p.s) || (p.s[p.pos] != '+' && p.s[p.pos] != '-') {
			return l, nil
		}
		op := p.s[p.pos]
		p.pos++
		r, err := p.term()
		if err != nil {
			return nil, err
		}
		l = bin{op, l, r}
	}
}

// term := factor (('*'|'/') factor)*
func (p *parser) term() (node, error) {
	l, err := p.factor()
	if err != nil {
		return nil, err
	}
	for {
		p.space()
		if p.pos >= len(p.s) || (p.s[p.pos] != '*' && p.s[p.pos] != '/') {
			return l, nil
		}
		op := p.s[p.pos]
		p.pos++
		r, err := p.factor()
		if err != nil {
			return nil, err
		}
		l = bin{op, l, r}
	}
}

// factor := number | letter | '(' expr ')' | '-' factor
func (p *parser) factor() (node, error) {
	p.space()
	if p.pos >= len(p.s) {
		return nil, invalid("formula ends too early")
	}
	c := p.s[p.pos]
	switch {
	case c == '(':
		p.pos++
		n, err := p.expr()
		if err != nil {
			return nil, err
		}
		p.space()
		if p.pos >= len(p.s) || p.s[p.pos] != ')' {
			return nil, invalid("formula: missing )")
		}
		p.pos++
		return n, nil
	case c == '-':
		p.pos++
		n, err := p.factor()
		return neg{n}, err
	case c >= 'A' && c <= 'Z':
		i := int(c - 'A')
		if i >= p.metrics {
			return nil, invalid("formula uses %c but there are only %d metrics", c, p.metrics)
		}
		p.pos++
		return ref(i), nil
	case unicode.IsDigit(rune(c)) || c == '.':
		start := p.pos
		for p.pos < len(p.s) && (unicode.IsDigit(rune(p.s[p.pos])) || p.s[p.pos] == '.') {
			p.pos++
		}
		f, err := strconv.ParseFloat(p.s[start:p.pos], 64)
		if err != nil {
			return nil, invalid("formula: bad number %q", p.s[start:p.pos])
		}
		return num(f), nil
	}
	return nil, invalid("formula: unexpected %q", string(c))
}
