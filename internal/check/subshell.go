package check

import (
	"path"
	"regexp"
	"strconv"
	"strings"
)

// The unchecked-subshell parser, as check-shell-portability.sh's subshell.awk reads a unit. Measured on
// 10.9.5, whose /bin/sh is Apple's bash 3.2.53: under -e a failing ( ) subshell, or a (( )) command,
// whose status nothing reads does not stop the script. It does stop when followed by || or && (or | or
// &), when it is an if/while/until condition or negated, when the next command reads $?, when it is a
// function's body or its last command, or the last command of a subshell, a $( ), or the script.

type uncheckedSubshell struct{ line, kind string }

type unitResult struct {
	file                string
	negations           []string
	unchecked           []uncheckedSubshell
	parseErr, parseLine string
}

type ssNode struct {
	kind             string
	anc, line, cline int
	ign, ok, ig, fb  bool
	tailof           int
	pipeTail         bool
	from, to         int
}

type ssParser struct {
	S          string
	L, P, LINE int
	raw        []string
	n          int
	PB         bool
	TT, TV     string
	TS, TL     int
	TQ         bool
	PTT, PTV   string
	PTS, PTL   int
	PTQ        bool
	HD         []string
	nodes      []ssNode
	abort      bool
	err        string
	errl       int
	cur        int
	cign       bool
	aend       int
	cmd        func(word string, line int, dynamic bool)
	ifs        func(cond string, from, to int)
}

var (
	digit       = regexp.MustCompile(`[0-9]`)
	arrayAssign = regexp.MustCompile(`^[A-Za-z_][A-Za-z_0-9]*(\[.*\])?\+?$`)
	readsStatus = regexp.MustCompile(`[$][?]|[$][{][?][}]`)
	fnParen     = regexp.MustCompile(`^[ \t]*\(`)
	fnDefParens = regexp.MustCompile(`^[ \t]*\([ \t]*\)`)
	fnName      = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.:@-]*$`)
	exemptLine  = regexp.MustCompile(`portability-ok:[ \t]*[^ \t]`)
)

func parseUnit(u shellUnit) unitResult {
	res := unitResult{file: u.file}
	if len(u.raw) == 0 {
		return res
	}
	p := &ssParser{raw: u.raw, n: len(u.raw), P: 1, LINE: 1}
	p.S = strings.Join(u.raw, "\n") + "\n"
	p.L = len(p.S)
	p.nodes = []ssNode{{}}
	t := p.parseList("top", 0, false)
	if !p.abort {
		p.nextToken()
		if p.TT != "EOF" {
			p.die("unexpected '" + p.TV + "'")
		}
	}
	ln := func(l int) string {
		if l >= 1 && l <= len(u.lines) {
			return strconv.Itoa(u.lines[l-1])
		}
		if l > len(u.lines) && len(u.lines) > 0 {
			return strconv.Itoa(u.lines[len(u.lines)-1])
		}
		return ""
	}
	if p.abort {
		res.parseErr, res.parseLine = p.err, ln(p.errl)
		return res
	}
	for i := 1; i < len(p.nodes); i++ {
		if p.nodes[i].kind == "neg" && p.inCondition(i) {
			res.negations = append(res.negations, ln(p.nodes[i].line))
		}
	}
	if t != 0 {
		p.nodes[t].tailof = -1
	}
	exiting := exitingFunctions(u.raw)
	for i := 1; i < len(p.nodes); i++ {
		k := p.nodes[i].kind
		if p.nodes[i].pipeTail {
			if !stops(awkSubstr(p.S, p.nodes[i].from, p.nodes[i].to-p.nodes[i].from), exiting) {
				continue
			}
			k = "pipe"
		} else if k != "subshell" && k != "arith" {
			continue
		}
		if !p.masked(i) || p.exempt(p.nodes[i].line) || p.exempt(p.nodes[i].cline) {
			continue
		}
		res.unchecked = append(res.unchecked, uncheckedSubshell{ln(p.nodes[i].line), k})
	}
	return res
}

func (p *ssParser) inCondition(i int) bool {
	if p.nodes[i].ign {
		return true
	}
	for a := p.nodes[i].anc; a > 0; a = p.nodes[a].anc {
		if p.nodes[a].ign {
			return true
		}
	}
	return false
}

func (p *ssParser) exempt(l int) bool { return l > 0 && l <= p.n && exemptLine.MatchString(p.raw[l-1]) }

func (p *ssParser) masked(i int) bool {
	nd := p.nodes[i]
	if nd.fb || nd.ok || nd.ign {
		return false
	}
	for a := nd.anc; a > 0; a = p.nodes[a].anc {
		if p.nodes[a].ign || p.nodes[a].ig {
			return false
		}
	}
	m := i
	for p.nodes[m].tailof != 0 {
		q := p.nodes[m].tailof
		if q < 0 {
			return false
		}
		if p.nodes[q].kind == "subshell" || p.nodes[q].fb || p.nodes[q].ok {
			return false
		}
		m = q
	}
	return true
}

func (p *ssParser) die(msg string) {
	if !p.abort {
		p.err, p.errl = msg, p.LINE
	}
	p.abort = true
}

func (p *ssParser) newnode(k string, l int) int {
	p.nodes = append(p.nodes, ssNode{kind: k, anc: p.cur, ign: p.cign, line: l})
	return len(p.nodes) - 1
}

func (p *ssParser) ch(i int) string { return awkSubstr(p.S, i, 1) }

func (p *ssParser) advTo(x int) {
	for p.P < x {
		if p.ch(p.P) == "\n" {
			p.LINE++
		}
		p.P++
	}
}

func (p *ssParser) unget() {
	p.PB = true
	p.PTT, p.PTV, p.PTS, p.PTL, p.PTQ = p.TT, p.TV, p.TS, p.TL, p.TQ
}

func (p *ssParser) nextToken() {
	if p.PB {
		p.PB = false
		p.TT, p.TV, p.TS, p.TL, p.TQ = p.PTT, p.PTV, p.PTS, p.PTL, p.PTQ
		return
	}
	p.lex()
}

func (p *ssParser) lex() {
	if p.abort {
		p.TT, p.TV, p.TS, p.TL, p.TQ = "EOF", "", p.L+1, p.LINE, false
		return
	}
	var c string
	for {
		c = p.ch(p.P)
		if c == " " || c == "\t" || c == "\r" {
			p.P++
			continue
		}
		if c == `\` && p.ch(p.P+1) == "\n" {
			p.P += 2
			p.LINE++
			continue
		}
		if c == "#" {
			for p.P <= p.L && p.ch(p.P) != "\n" {
				p.P++
			}
			continue
		}
		break
	}
	p.TS, p.TL, p.TQ = p.P, p.LINE, false
	if p.P > p.L {
		p.TT, p.TV = "EOF", ""
		return
	}
	if c == "\n" {
		p.P++
		p.LINE++
		p.TT, p.TV = "NL", "\n"
		p.heredocs()
		return
	}
	c2, c3 := awkSubstr(p.S, p.P, 2), awkSubstr(p.S, p.P, 3)
	if c3 == ";;&" || c3 == "&>>" || c3 == "<<<" {
		p.TT, p.TV = "OP", c3
		p.P += 3
		return
	}
	if c3 == "<<-" {
		p.P += 3
		p.heredocWord(true)
		p.TT, p.TV = "OP", "<<"
		return
	}
	if c2 == "<<" {
		p.P += 2
		p.heredocWord(false)
		p.TT, p.TV = "OP", "<<"
		return
	}
	if c2 == "<(" || c2 == ">(" {
		p.word()
		return
	}
	switch c2 {
	case "&&", "||", ";;", ";&", "|&", "&>", ">>", "<&", ">&", "<>", ">|":
		p.TT, p.TV = "OP", c2
		p.P += 2
		return
	}
	if strings.Contains("&|;()<>", c) {
		p.TT, p.TV = "OP", c
		p.P++
		return
	}
	if digit.MatchString(c) {
		i := p.P
		for digit.MatchString(p.ch(i)) {
			i++
		}
		if p.ch(i) == "<" || p.ch(i) == ">" {
			p.P = i
			p.lex()
			p.TS = i
			return
		}
	}
	p.word()
}

func (p *ssParser) word() {
	start, sl, q := p.P, p.LINE, false
	for p.P <= p.L && !p.abort {
		c := p.ch(p.P)
		if c == `\` {
			if p.ch(p.P+1) == "\n" {
				p.LINE++
			}
			p.P += 2
			q = true
			continue
		}
		if c == "'" {
			q = true
			p.P++
			p.squote()
			continue
		}
		if c == `"` {
			q = true
			p.P++
			p.dquote()
			continue
		}
		if c == "`" {
			q = true
			p.P++
			p.backtick()
			continue
		}
		if c == "$" {
			p.dollar()
			continue
		}
		if (c == "<" || c == ">") && p.ch(p.P+1) == "(" {
			p.P += 2
			p.subparse()
			continue
		}
		if strings.Contains("@!+*?", c) && p.ch(p.P+1) == "(" {
			p.P++
			p.parens()
			continue
		}
		if c == "=" && p.ch(p.P+1) == "(" && arrayAssign.MatchString(awkSubstr(p.S, start, p.P-start)) {
			p.P++
			p.parens()
			continue
		}
		if strings.Contains(" \t\r\n;&|()<>", c) {
			break
		}
		p.P++
	}
	p.TT, p.TV, p.TS, p.TL, p.TQ = "W", awkSubstr(p.S, start, p.P-start), start, sl, q
}

func (p *ssParser) squote() {
	for p.P <= p.L {
		c := p.ch(p.P)
		p.P++
		if c == "\n" {
			p.LINE++
		}
		if c == "'" {
			return
		}
	}
	p.die("unterminated single quote")
}

func (p *ssParser) dquote() {
	for p.P <= p.L && !p.abort {
		c := p.ch(p.P)
		if c == `\` {
			if p.ch(p.P+1) == "\n" {
				p.LINE++
			}
			p.P += 2
			continue
		}
		if c == `"` {
			p.P++
			return
		}
		if c == "`" {
			p.P++
			p.backtick()
			continue
		}
		if c == "$" {
			p.dollar()
			continue
		}
		if c == "\n" {
			p.LINE++
		}
		p.P++
	}
	p.die("unterminated double quote")
}

func (p *ssParser) backtick() {
	for p.P <= p.L {
		c := p.ch(p.P)
		if c == `\` {
			if p.ch(p.P+1) == "\n" {
				p.LINE++
			}
			p.P += 2
			continue
		}
		p.P++
		if c == "\n" {
			p.LINE++
		}
		if c == "`" {
			return
		}
	}
	p.die("unterminated backquote")
}

func (p *ssParser) dollar() {
	c := p.ch(p.P + 1)
	if c == "(" {
		if p.ch(p.P+2) == "(" && p.arithEnd(p.P+3) {
			p.advTo(p.aend)
			return
		}
		p.P += 2
		p.subparse()
		return
	}
	if c == "{" {
		p.P += 2
		p.braces()
		return
	}
	if c == "'" {
		p.P += 2
		for p.P <= p.L {
			c := p.ch(p.P)
			if c == `\` {
				p.P += 2
				continue
			}
			p.P++
			if c == "\n" {
				p.LINE++
			}
			if c == "'" {
				return
			}
		}
		p.die("unterminated $'")
		return
	}
	p.P++
}

func (p *ssParser) arithEnd(i int) bool {
	d := 0
	for i <= p.L {
		c := p.ch(i)
		if c == "(" {
			d++
		} else if c == ")" {
			if d > 0 {
				d--
			} else {
				if p.ch(i+1) == ")" {
					p.aend = i + 2
					return true
				}
				return false
			}
		}
		i++
	}
	return false
}

// nested scans a ${ } or an extglob/array ( ) to its close, through quotes and expansions.
func (p *ssParser) nested(open, close string, d int, unterminated string) {
	for p.P <= p.L && !p.abort {
		c := p.ch(p.P)
		if c == `\` {
			if p.ch(p.P+1) == "\n" {
				p.LINE++
			}
			p.P += 2
			continue
		}
		if c == "'" {
			p.P++
			p.squote()
			continue
		}
		if c == `"` {
			p.P++
			p.dquote()
			continue
		}
		if c == "`" {
			p.P++
			p.backtick()
			continue
		}
		if c == "$" {
			p.dollar()
			continue
		}
		if c == open {
			d++
		}
		if c == close {
			d--
			if d == 0 {
				p.P++
				return
			}
		}
		if c == "\n" {
			p.LINE++
		}
		p.P++
	}
	p.die(unterminated)
}

func (p *ssParser) braces() { p.nested("{", "}", 1, "unterminated ${") }

func (p *ssParser) parens() { p.nested("(", ")", 0, "unterminated (") }

func (p *ssParser) subparse() {
	nd := p.newnode("cmdsub", p.LINE)
	p.nodes[nd].ig = true
	so, si := p.cur, p.cign
	t := p.parseList("paren", nd, false)
	if t != 0 {
		p.nodes[t].tailof = nd
	}
	p.cur, p.cign = so, si
	p.nextToken()
	if !(p.TT == "OP" && p.TV == ")") {
		p.die("unclosed $(")
	}
}

func (p *ssParser) heredocWord(strip bool) {
	for p.ch(p.P) == " " || p.ch(p.P) == "\t" {
		p.P++
	}
	d := ""
	for p.P <= p.L {
		c := p.ch(p.P)
		if strings.Contains(" \t\n;&|()<>", c) {
			break
		}
		if c == "'" || c == `"` {
			p.P++
			for p.P <= p.L && p.ch(p.P) != c {
				d += p.ch(p.P)
				p.P++
			}
			p.P++
			continue
		}
		if c == `\` {
			d += p.ch(p.P + 1)
			p.P += 2
			continue
		}
		d += c
		p.P++
	}
	if d == "" {
		p.die("heredoc without a delimiter")
		return
	}
	if strip {
		p.HD = append(p.HD, "-"+d)
	} else {
		p.HD = append(p.HD, "+"+d)
	}
}

func (p *ssParser) heredocs() {
	for len(p.HD) > 0 {
		e := p.HD[0]
		p.HD = p.HD[1:]
		strip, d := e[0] == '-', e[1:]
		for {
			if p.LINE > p.n {
				p.die("heredoc " + d + " never ends")
				return
			}
			s := p.raw[p.LINE-1]
			p.P += len(s) + 1
			p.LINE++
			s = strings.TrimSuffix(s, "\r")
			if strip {
				s = strings.TrimLeft(s, "\t")
			}
			if s == d {
				break
			}
		}
	}
}

func (p *ssParser) isTerm(k string) bool {
	if p.TT == "OP" {
		switch k {
		case "paren":
			return p.TV == ")"
		case "case":
			return p.TV == ";;" || p.TV == ";&" || p.TV == ";;&"
		}
		return false
	}
	if p.TT != "W" || p.TQ {
		return false
	}
	switch k {
	case "brace":
		return p.TV == "}"
	case "then":
		return p.TV == "then"
	case "fi_else":
		return p.TV == "elif" || p.TV == "else" || p.TV == "fi"
	case "do":
		return p.TV == "do"
	case "done":
		return p.TV == "done"
	case "case":
		return p.TV == "esac"
	}
	return false
}

func (p *ssParser) skipnl() {
	p.nextToken()
	for p.TT == "NL" {
		p.nextToken()
	}
	p.unget()
}

func (p *ssParser) expectw(w string) {
	p.nextToken()
	if !(p.TT == "W" && !p.TQ && p.TV == w) {
		p.die("expected '" + w + "', found '" + p.TV + "'")
	}
}

func (p *ssParser) parseList(k string, owner int, ignf bool) int {
	so, si := p.cur, p.cign
	p.cur, p.cign = owner, ignf
	tail, pend := 0, 0
	for !p.abort {
		p.nextToken()
		if p.TT == "NL" {
			continue
		}
		if p.TT == "EOF" {
			if k != "top" {
				p.die("unexpected end of file")
			}
			break
		}
		if p.isTerm(k) {
			p.unget()
			break
		}
		p.unget()
		st := p.TS
		t := p.parseAndOr()
		p.nextToken()
		if pend != 0 && readsStatus.MatchString(awkSubstr(p.S, st, p.TS-st)) {
			p.nodes[pend].ok = true
		}
		pend = 0
		if p.TT == "OP" && p.TV == "&" {
			if t != 0 {
				p.nodes[t].ok = true
			}
			tail = 0
			continue
		}
		if (p.TT == "OP" && p.TV == ";") || p.TT == "NL" {
			pend, tail = t, t
			continue
		}
		p.unget()
		tail = t
		break
	}
	p.cur, p.cign = so, si
	return tail
}

func (p *ssParser) parseAndOr() int {
	for {
		t := p.parsePipeline()
		if p.abort {
			return 0
		}
		p.nextToken()
		if p.TT == "OP" && (p.TV == "&&" || p.TV == "||") {
			if t != 0 {
				p.nodes[t].ok, p.nodes[t].ig = true, true
			}
			p.skipnl()
			continue
		}
		p.unget()
		return t
	}
}

func (p *ssParser) parsePipeline() int {
	neg := false
	p.nextToken()
	if p.TT == "W" && !p.TQ && p.TV == "!" {
		neg = true
		p.newnode("neg", p.TL)
	} else if !(p.TT == "W" && !p.TQ && p.TV == "time") {
		p.unget()
	}
	si := p.cign
	if neg {
		p.cign = true
	}
	t, n, from := 0, 0, 0
	for {
		p.nextToken()
		from = p.TS
		p.unget()
		t = p.parseCommand()
		n++
		if p.abort {
			break
		}
		p.nextToken()
		if p.TT == "OP" && (p.TV == "|" || p.TV == "|&") {
			if t != 0 {
				p.nodes[t].ok = true
			}
			p.skipnl()
			continue
		}
		p.unget()
		break
	}
	p.cign = si
	// spec: rules_portability_test.go "pipe-compound" -- 10.9's sh (bash 3.2.53) does not stop under -e when a
	//       pipeline's last command is a compound one (while, until, for, { }, if, case) that fails; a simple
	//       command or a function there does stop it. A ( ) there is already an unchecked subshell.
	if n > 1 && t != 0 {
		switch p.nodes[t].kind {
		case "loop", "brace", "if", "case":
			p.nodes[t].pipeTail, p.nodes[t].from, p.nodes[t].to = true, from, p.P
		}
	}
	if neg && t != 0 {
		p.nodes[t].ok, p.nodes[t].ig = true, true
	}
	return t
}

func (p *ssParser) isRedir() bool {
	return p.TT == "OP" && (strings.HasPrefix(p.TV, "<") || strings.HasPrefix(p.TV, ">") || strings.HasPrefix(p.TV, "&>"))
}

func (p *ssParser) redirs() {
	for {
		p.nextToken()
		if p.isRedir() {
			if p.TV != "<<" {
				p.nextToken()
				if p.TT != "W" {
					p.die("redirection without a target")
					return
				}
			}
			continue
		}
		p.unget()
		return
	}
}

// commandPrefixes run the word after them (and their own flags) as the command.
var commandPrefixes = map[string]bool{"sudo": true, "doas": true, "env": true, "command": true, "builtin": true, "exec": true,
	"nice": true, "nohup": true, "xcrun": true, "arch": true, "caffeinate": true, "time": true}

// prefixArgFlags are a prefix's flags whose argument is the next word.
var prefixArgFlags = map[string]map[string]bool{
	"sudo":  {"-u": true, "-g": true, "-C": true, "-D": true, "-h": true, "-p": true, "-r": true, "-t": true, "-U": true},
	"doas":  {"-u": true, "-C": true},
	"env":   {"-u": true, "-C": true, "-S": true, "-P": true},
	"nice":  {"-n": true},
	"xcrun": {"-sdk": true, "--sdk": true, "-toolchain": true, "--toolchain": true},
	"arch":  {"-arch": true, "-e": true},
}

var shellAssign = regexp.MustCompile(`^[A-Za-z_][A-Za-z_0-9]*(\[[^]]*\])?\+?=`)

// commandWord is a word as the shell runs it: quotes and backslashes gone, a variable or substitution unknown.
func commandWord(w string) (string, bool) {
	if strings.ContainsAny(w, "$`") {
		return "", false
	}
	return strings.NewReplacer(`'`, "", `"`, "", `\`, "").Replace(w), true
}

func (p *ssParser) simple() int {
	at, prefix, skip := true, "", false
	for {
		p.nextToken()
		if p.TT == "W" {
			if skip {
				skip = false
				continue
			}
			if at && p.cmd != nil {
				w, known := commandWord(p.TV)
				switch {
				case prefix == "" && shellAssign.MatchString(p.TV):
				case prefix != "" && (strings.HasPrefix(w, "-") || shellAssign.MatchString(p.TV)):
					if (prefix == "command" && (w == "-v" || w == "-V")) || (prefix == "xcrun" && (w == "-f" || w == "--find")) {
						at = false
					}
					skip = prefixArgFlags[prefix][w]
				case !known:
					p.cmd(p.TV, p.TL, true)
					at = false
				default:
					p.cmd(w, p.TL, false)
					if commandPrefixes[path.Base(w)] {
						prefix = path.Base(w)
					} else {
						at = false
					}
				}
			}
			continue
		}
		if p.isRedir() {
			if p.TV != "<<" {
				p.nextToken()
				if p.TT != "W" {
					p.die("redirection without a target")
					return 0
				}
			}
			continue
		}
		p.unget()
		return 0
	}
}

func (p *ssParser) body(nd int, k string) {
	if t := p.parseList(k, nd, false); t != 0 {
		p.nodes[t].tailof = nd
	}
}

func (p *ssParser) parseCommand() int {
	p.nextToken()
	if p.TT == "OP" && p.TV == "(" {
		l := p.TL
		if p.ch(p.P) == "(" && p.arithEnd(p.P+1) {
			p.advTo(p.aend)
			nd := p.newnode("arith", l)
			p.nodes[nd].cline = p.LINE
			p.redirs()
			return nd
		}
		nd := p.newnode("subshell", l)
		p.body(nd, "paren")
		p.nextToken()
		if !(p.TT == "OP" && p.TV == ")") {
			p.die("unclosed subshell")
			return 0
		}
		p.nodes[nd].cline = p.TL
		p.redirs()
		return nd
	}
	if p.isRedir() {
		p.unget()
		return p.simple()
	}
	if p.TT != "W" {
		p.die("unexpected '" + p.TV + "'")
		return 0
	}
	w, l := p.TV, p.TL
	if !p.TQ {
		switch w {
		case "{":
			nd := p.newnode("brace", l)
			p.body(nd, "brace")
			p.expectw("}")
			p.redirs()
			return nd
		case "if":
			nd := p.newnode("if", l)
			st := p.TS
			p.parseList("then", nd, true)
			p.expectw("then")
			cond, from := awkSubstr(p.S, st, p.TS-st), p.TL
			p.body(nd, "fi_else")
			for first := true; ; first = false {
				p.nextToken()
				if first && p.ifs != nil {
					p.ifs(cond, from, p.TL)
				}
				if p.TT == "W" && p.TV == "elif" {
					p.parseList("then", nd, true)
					p.expectw("then")
					p.body(nd, "fi_else")
					continue
				}
				if p.TT == "W" && p.TV == "else" {
					p.body(nd, "fi_else")
					continue
				}
				if p.TT == "W" && p.TV == "fi" {
					break
				}
				p.die("expected fi")
				return 0
			}
			p.redirs()
			return nd
		case "while", "until":
			nd := p.newnode("loop", l)
			p.parseList("do", nd, true)
			p.expectw("do")
			p.body(nd, "done")
			p.expectw("done")
			p.redirs()
			return nd
		case "for", "select":
			nd := p.newnode("loop", l)
			prev, cnt := "", 0
			for {
				p.nextToken()
				if p.TT == "EOF" || p.abort {
					p.die("for without do")
					return 0
				}
				if p.TT == "W" && !p.TQ && p.TV == "do" && (prev == ";" || prev == "NL" || cnt == 1) {
					break
				}
				if p.TT == "NL" {
					prev = "NL"
				} else {
					prev = p.TV
				}
				cnt++
			}
			p.body(nd, "done")
			p.expectw("done")
			p.redirs()
			return nd
		case "case":
			nd := p.newnode("case", l)
			p.nextToken()
			p.skipnl()
			p.expectw("in")
			for {
				p.skipnl()
				p.nextToken()
				if p.TT == "W" && !p.TQ && p.TV == "esac" {
					break
				}
				if p.TT == "OP" && p.TV == "(" {
					p.nextToken()
				}
				for !(p.TT == "OP" && p.TV == ")") {
					if p.TT == "EOF" || p.abort {
						p.die("unclosed case pattern")
						return 0
					}
					p.nextToken()
				}
				p.body(nd, "case")
				p.nextToken()
				if p.TT == "OP" && (p.TV == ";;" || p.TV == ";&" || p.TV == ";;&") {
					continue
				}
				if p.TT == "W" && !p.TQ && p.TV == "esac" {
					break
				}
				p.die("expected ;; or esac")
				return 0
			}
			p.redirs()
			return nd
		case "[[":
			for {
				p.nextToken()
				if p.TT == "W" && p.TV == "]]" {
					break
				}
				if p.TT == "EOF" || p.abort {
					p.die("unclosed [[")
					return 0
				}
			}
			p.simple()
			return 0
		case "function":
			p.nextToken()
			if fnParen.MatchString(awkSubstr(p.S, p.P, 64)) {
				p.nextToken()
				p.nextToken()
			}
			p.skipnl()
			if nd := p.parseCommand(); nd != 0 {
				p.nodes[nd].fb = true
			}
			return 0
		case "@test":
			for {
				p.nextToken()
				if p.TT == "W" && !p.TQ && p.TV == "{" {
					break
				}
				if p.TT == "NL" || p.TT == "EOF" || p.abort {
					p.die("@test without {")
					return 0
				}
			}
			nd := p.newnode("brace", l)
			p.nodes[nd].fb = true
			p.body(nd, "brace")
			p.expectw("}")
			return 0
		case "}", "then", "fi", "do", "done", "esac", "elif", "else", "in":
			p.die("unexpected '" + w + "'")
			return 0
		}
	}
	if fnName.MatchString(w) && fnDefParens.MatchString(awkSubstr(p.S, p.P, 64)) {
		p.nextToken()
		p.nextToken()
		p.skipnl()
		if nd := p.parseCommand(); nd != 0 {
			p.nodes[nd].fb = true
		}
		return 0
	}
	p.unget()
	return p.simple()
}

type commandHit struct {
	word string
	line int
	// dynamic marks a word with a $ or backquote in it, which is as written, not as the shell runs it.
	dynamic bool
}

// commandWords lists the words a script runs at command position, with their lines; ok is false
// when the script does not parse.
func commandWords(raw []string) (hits []commandHit, ok bool) {
	hits, _, ok = commandsAndIfs(raw)
	return hits, ok
}

// ifBlock is an if's condition, as written, and the lines its then-branch spans, from the then to
// the elif, else or fi that ends it.
type ifBlock struct {
	cond     string
	from, to int
}

// commandsAndIfs is commandWords with each if's condition and then-branch lines.
func commandsAndIfs(raw []string) (hits []commandHit, ifs []ifBlock, ok bool) {
	if len(raw) == 0 {
		return nil, nil, true
	}
	p := &ssParser{raw: raw, n: len(raw), P: 1, LINE: 1, S: strings.Join(raw, "\n") + "\n"}
	p.L = len(p.S)
	p.nodes = []ssNode{{}}
	p.cmd = func(w string, l int, dyn bool) { hits = append(hits, commandHit{w, l, dyn}) }
	p.ifs = func(c string, from, to int) { ifs = append(ifs, ifBlock{c, from, to}) }
	p.parseList("top", 0, false)
	if !p.abort {
		p.nextToken()
		if p.TT != "EOF" {
			p.die("unexpected '" + p.TV + "'")
		}
	}
	return hits, ifs, !p.abort
}

var (
	exitWord = regexp.MustCompile(`(^|[;&|{( \t])(exit|return)([ \t;)}]|$)`)
	exitOnly = regexp.MustCompile(`(^|[;&|{( \t])exit([ \t;)}]|$)`)
	fnDef    = regexp.MustCompile(`^[ \t]*(function[ \t]+)?([A-Za-z_][A-Za-z0-9_]*)[ \t]*\([ \t]*\)`)
	fnEnd    = regexp.MustCompile(`^[ \t]*}[ \t]*$`)
	callWord = regexp.MustCompile(`(?:^|[ \t;&|({!])([A-Za-z_][A-Za-z0-9_]*)(?:[ \t;)}]|$)`)
	squoted  = regexp.MustCompile(`'[^']*'`)
	dquoted  = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
)

// stops is whether text runs exit or return, or calls a function in exiting:
// what a pipeline's compound tail means to stop the script with, and on 10.9 does not. A function that only
// returns is a predicate, not a stop.
func stops(text string, exiting map[string]bool) bool { return stopsIn(text, exiting, exitWord) }

func stopsIn(text string, exiting map[string]bool, word *regexp.Regexp) bool {
	for _, l := range strings.Split(dquoted.ReplaceAllString(squoted.ReplaceAllString(text, "''"), `""`), "\n") {
		if commentOnly.MatchString(l) {
			continue
		}
		if word.MatchString(l) {
			return true
		}
		for _, m := range callWord.FindAllStringSubmatch(strings.ReplaceAll(l, " ", "  "), -1) {
			if exiting[m[1]] {
				return true
			}
		}
	}
	return false
}

// exitingFunctions names the functions a unit defines whose body exits, or calls one that does.
func exitingFunctions(raw []string) map[string]bool {
	bodies := map[string]string{}
	for i := 0; i < len(raw); i++ {
		m := fnDef.FindStringSubmatch(raw[i])
		if m == nil {
			continue
		}
		b := raw[i][len(m[0]):]
		if !strings.Contains(b, "}") || strings.Count(b, "{") > strings.Count(b, "}") {
			for i++; i < len(raw) && !fnEnd.MatchString(raw[i]); i++ {
				b += "\n" + raw[i]
			}
		}
		bodies[m[2]] = b
	}
	ex := map[string]bool{}
	for changed := true; changed; {
		changed = false
		for n, b := range bodies {
			if !ex[n] && stopsIn(b, ex, exitOnly) {
				ex[n], changed = true, true
			}
		}
	}
	return ex
}
