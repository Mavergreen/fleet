package check

import (
	"errors"
	"sort"
	"strings"
)

// expr is a GitHub Actions if: expression reduced to boolean structure: "||", "&&" and "!" over atoms.
// An atom is a comparison (lhs == 'literal', != folded into a "!"), a bare operand's truthiness, or a
// function call other than the status ones: success() and always() are true and cancelled() false, since
// what a rule here asks is which outputs a job runs on, not what its needs concluded.
type expr struct {
	op    string // "||", "&&", "!", "atom", "const"
	kids  []*expr
	atom  string // canonical key: lhs=='lit' for a comparison, else the operand's text
	lhs   string // a comparison's operand side, for display and for one-value-at-a-time exclusion
	lit   string // a comparison's literal, lowercased (GitHub compares strings ignoring case)
	value bool   // a const's value
}

func (e *expr) eval(asg map[string]bool) bool {
	switch e.op {
	case "||":
		for _, k := range e.kids {
			if k.eval(asg) {
				return true
			}
		}
		return false
	case "&&":
		for _, k := range e.kids {
			if !k.eval(asg) {
				return false
			}
		}
		return true
	case "!":
		return !e.kids[0].eval(asg)
	case "const":
		return e.value
	}
	return asg[e.atom]
}

// atoms adds every atom under e to m, keyed by its canonical text.
func (e *expr) atoms(m map[string]*expr) {
	if e.op == "atom" {
		m[e.atom] = e
	}
	for _, k := range e.kids {
		k.atoms(m)
	}
}

// show renders an atom as true or false.
func (e *expr) show(v bool) string {
	switch {
	case e.lhs != "" && v:
		return e.lhs + " == '" + e.lit + "'"
	case e.lhs != "":
		return e.lhs + " != '" + e.lit + "'"
	case v:
		return e.atom
	}
	return "!" + e.atom
}

// witness is the first assignment, over every atom of es, under which every e in es holds, rendered as
// "a and b"; ok is false when none does, or there are too many atoms to try (tooMany).
func witness(es ...*expr) (w string, ok, tooMany bool) {
	m := map[string]*expr{}
	for _, e := range es {
		e.atoms(m)
	}
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) > 16 {
		return "", false, true
	}
next:
	for mask := 0; mask < 1<<len(keys); mask++ {
		asg := map[string]bool{}
		val := map[string]string{}
		for i, k := range keys {
			v := mask&(1<<i) != 0
			asg[k] = v
			if a := m[k]; v && a.lhs != "" {
				if l, seen := val[a.lhs]; seen && l != a.lit {
					continue next
				}
				val[a.lhs] = a.lit
			}
		}
		for _, e := range es {
			if !e.eval(asg) {
				continue next
			}
		}
		var parts []string
		for _, k := range keys {
			parts = append(parts, m[k].show(asg[k]))
		}
		return strings.Join(parts, " and "), true, false
	}
	return "", false, false
}

var errExpr = errors.New("expression does not parse")

// stripExpr drops a ${{ }} wrapper and collapses whitespace.
func stripExpr(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "${{") && strings.HasSuffix(s, "}}") {
		s = strings.TrimSpace(s[3 : len(s)-2])
	}
	return strings.Join(strings.Fields(s), " ")
}

func parseExpr(s string) (*expr, error) {
	toks, err := exprTokens(stripExpr(s))
	if err != nil {
		return nil, err
	}
	p := &exprParser{toks: toks}
	e, err := p.or()
	if err != nil {
		return nil, err
	}
	if p.i != len(p.toks) {
		return nil, errExpr
	}
	return e, nil
}

func exprTokens(s string) ([]string, error) {
	var out []string
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == ' ':
			i++
		case c == '\'' || c == '"':
			j := i + 1
			for ; j < len(s); j++ {
				if s[j] == c {
					if c == '\'' && j+1 < len(s) && s[j+1] == '\'' {
						j++
						continue
					}
					break
				}
			}
			if j >= len(s) {
				return nil, errExpr
			}
			out = append(out, "'"+strings.ReplaceAll(s[i+1:j], "\"", "\"")+"'")
			i = j + 1
		case strings.HasPrefix(s[i:], "&&"), strings.HasPrefix(s[i:], "||"), strings.HasPrefix(s[i:], "=="),
			strings.HasPrefix(s[i:], "!="), strings.HasPrefix(s[i:], "<="), strings.HasPrefix(s[i:], ">="):
			out = append(out, s[i:i+2])
			i += 2
		case strings.ContainsRune("()!<>,", rune(c)):
			out = append(out, string(c))
			i++
		default:
			j := i
			for j < len(s) && !strings.ContainsRune(" '\"()!<>=,&|", rune(s[j])) {
				j++
			}
			if j == i {
				return nil, errExpr
			}
			out = append(out, s[i:j])
			i = j
		}
	}
	return out, nil
}

type exprParser struct {
	toks []string
	i    int
}

func (p *exprParser) peek() string {
	if p.i < len(p.toks) {
		return p.toks[p.i]
	}
	return ""
}

func (p *exprParser) list(op string, sub func() (*expr, error)) (*expr, error) {
	e, err := sub()
	if err != nil {
		return nil, err
	}
	kids := []*expr{e}
	for p.peek() == op {
		p.i++
		k, err := sub()
		if err != nil {
			return nil, err
		}
		if k.op == op {
			kids = append(kids, k.kids...)
		} else {
			kids = append(kids, k)
		}
	}
	if len(kids) == 1 {
		return e, nil
	}
	if e.op == op {
		kids = append(append([]*expr{}, e.kids...), kids[1:]...)
	}
	return &expr{op: op, kids: kids}, nil
}

func (p *exprParser) or() (*expr, error) { return p.list("||", p.and) }

func (p *exprParser) and() (*expr, error) { return p.list("&&", p.unary) }

func (p *exprParser) unary() (*expr, error) {
	if p.peek() == "!" {
		p.i++
		e, err := p.unary()
		if err != nil {
			return nil, err
		}
		if e.op == "const" {
			return &expr{op: "const", value: !e.value}, nil
		}
		return &expr{op: "!", kids: []*expr{e}}, nil
	}
	return p.cmp()
}

// operand is one side of a comparison, or a bare value: a literal, a property path, a call, or a
// parenthesized expression (whose text is kept only when it is compared).
type operand struct {
	text string
	lit  bool
	sub  *expr
}

func (p *exprParser) cmp() (*expr, error) {
	a, err := p.operand()
	if err != nil {
		return nil, err
	}
	op := p.peek()
	if op != "==" && op != "!=" && op != "<" && op != ">" && op != "<=" && op != ">=" {
		switch {
		case a.sub != nil:
			return a.sub, nil
		case a.lit:
			return &expr{op: "const", value: a.text != "''" && a.text != "0" && a.text != "false"}, nil
		}
		switch a.text {
		case "success()", "always()":
			return &expr{op: "const", value: true}, nil
		case "cancelled()":
			return &expr{op: "const", value: false}, nil
		}
		return &expr{op: "atom", atom: a.text}, nil
	}
	p.i++
	b, err := p.operand()
	if err != nil {
		return nil, err
	}
	if op != "==" && op != "!=" {
		return &expr{op: "atom", atom: a.text + op + b.text}, nil
	}
	if a.lit && !b.lit {
		a, b = b, a
	}
	var e *expr
	if b.lit && !a.lit {
		l := strings.ToLower(strings.Trim(b.text, "'"))
		e = &expr{op: "atom", atom: a.text + "=='" + l + "'", lhs: a.text, lit: l}
	} else {
		e = &expr{op: "atom", atom: a.text + "==" + b.text}
	}
	if op == "!=" {
		return &expr{op: "!", kids: []*expr{e}}, nil
	}
	return e, nil
}

func (p *exprParser) operand() (operand, error) {
	t := p.peek()
	switch {
	case t == "":
		return operand{}, errExpr
	case t == "(":
		start := p.i
		p.i++
		e, err := p.or()
		if err != nil || p.peek() != ")" {
			return operand{}, errExpr
		}
		p.i++
		return operand{text: strings.Join(p.toks[start:p.i], ""), sub: e}, nil
	case strings.HasPrefix(t, "'"):
		p.i++
		return operand{text: t, lit: true}, nil
	case strings.ContainsAny(t, "()!<>=,&|"):
		return operand{}, errExpr
	}
	p.i++
	if t == "true" || t == "false" || t == "null" || (t[0] >= '0' && t[0] <= '9') || t[0] == '-' {
		return operand{text: t, lit: true}, nil
	}
	if p.peek() != "(" {
		return operand{text: t}, nil
	}
	p.i++
	var args []string
	for p.peek() != ")" {
		a, err := p.operand()
		if err != nil {
			return operand{}, err
		}
		args = append(args, a.text)
		if p.peek() == "," {
			p.i++
		} else if p.peek() != ")" {
			return operand{}, errExpr
		}
	}
	p.i++
	return operand{text: t + "(" + strings.Join(args, ",") + ")"}, nil
}
