package main

import (
	"fmt"
	"regexp"
	"strings"
)

// Live tail reads new logs with SLS consumption (PullLogs), which filters with SPL instead of the
// index. tailSPL turns a log query into that SPL: the search part becomes a where clause and the
// SPL after it is kept. Fields renamed by the rules are written under their SLS names first.
//
//	service: api and level: ERROR | where cost > 100
//	→ * | where regexp_like("__tag__:_container_name_", '(?i)…api…') and regexp_like("level", …) | where cost > 100
//
// SQL cannot be tailed, and neither can full-text words: SPL has no search across all fields.
// Without any condition it returns "": consumption then reads every log (PullLogs rejects an SPL
// without a pipe, such as a bare `*`).
func tailSPL(query string, view *logsView) (string, error) {
	q := strings.TrimSpace(searchRenamed(strings.TrimSpace(query), view))
	if q == "" {
		q = "*"
	}
	if isSQL(q) {
		return "", userError("live tail cannot run SQL: use a search or SPL statement")
	}
	search, rest := splitStatement(q)
	where, err := searchToSPL(search)
	if err != nil {
		return "", err
	}
	rest = strings.TrimSpace(rest)
	if where == "" && rest == "" {
		return "", nil
	}
	spl := "*"
	if where != "" {
		spl += " | where " + where
	}
	if rest != "" {
		spl += " " + rest
	}
	return spl, nil
}

// searchToSPL translates SLS search syntax to an SPL condition; "" matches everything.
//
// SLS matches `key: value` against the tokens of the field, case-insensitively: a regex anchored at
// the default token delimiters does the same; `*` in a value matches the rest of a token.
// Comparisons (`>`, `>=`, `<`, `<=`, `=`) and ranges (`in [a b)`) compare numbers.
func searchToSPL(search string) (string, error) {
	toks, err := lexSearch(search)
	if err != nil {
		return "", err
	}
	p := &searchParser{toks: toks}
	if len(toks) == 0 {
		return "", nil
	}
	cond, err := p.or()
	if err != nil {
		return "", err
	}
	if p.pos < len(p.toks) {
		return "", userError("live tail: unexpected %q in the search", p.toks[p.pos].text)
	}
	return cond, nil
}

type searchToken struct {
	text   string
	quoted bool // a "double-quoted" string; text is unquoted
}

// lexSearch splits a search into words, quoted strings, parentheses, brackets and operators.
func lexSearch(s string) ([]searchToken, error) {
	var toks []searchToken
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case isSpace(c) || c == '\r':
			i++
		case c == '"':
			var b strings.Builder
			j := i + 1
			for ; j < len(s) && s[j] != '"'; j++ {
				if s[j] == '\\' && j+1 < len(s) {
					j++
				}
				b.WriteByte(s[j])
			}
			if j >= len(s) {
				return nil, userError("live tail: unterminated quote in the search")
			}
			toks = append(toks, searchToken{text: b.String(), quoted: true})
			i = j + 1
		case strings.ContainsRune("()[]", rune(c)):
			toks = append(toks, searchToken{text: string(c)})
			i++
		case c == '>' || c == '<' || c == '=':
			if i+1 < len(s) && s[i+1] == '=' && c != '=' {
				toks = append(toks, searchToken{text: s[i : i+2]})
				i += 2
			} else {
				toks = append(toks, searchToken{text: string(c)})
				i++
			}
		default:
			j := i
			for j < len(s) && !isSpace(s[j]) && s[j] != '\r' && !strings.ContainsRune(`"()[]<>=`, rune(s[j])) {
				j++
			}
			toks = append(toks, searchToken{text: s[i:j]})
			i = j
		}
	}
	return toks, nil
}

type searchParser struct {
	toks []searchToken
	pos  int
}

func (p *searchParser) peek() (searchToken, bool) {
	if p.pos < len(p.toks) {
		return p.toks[p.pos], true
	}
	return searchToken{}, false
}

func (p *searchParser) keyword(word string) bool {
	t, ok := p.peek()
	return ok && !t.quoted && strings.EqualFold(t.text, word)
}

func (p *searchParser) or() (string, error) {
	left, err := p.and()
	if err != nil {
		return "", err
	}
	matchAll := left == ""
	parts := []string{left}
	for p.keyword("or") {
		p.pos++
		right, err := p.and()
		if err != nil {
			return "", err
		}
		if right == "" {
			matchAll = true
		}
		parts = append(parts, right)
	}
	if matchAll {
		return "", nil
	}
	return joinConditions(parts, " or "), nil
}

// and reads conditions joined by "and" or by plain spaces, as SLS search does.
func (p *searchParser) and() (string, error) {
	var parts []string
	for {
		t, ok := p.peek()
		if !ok || (!t.quoted && (t.text == ")" || strings.EqualFold(t.text, "or"))) {
			break
		}
		if p.keyword("and") {
			p.pos++
			continue
		}
		c, err := p.unary()
		if err != nil {
			return "", err
		}
		parts = append(parts, c)
	}
	if len(parts) == 0 {
		return "", userError("live tail: a condition is missing in the search")
	}
	return joinConditions(parts, " and "), nil
}

func joinConditions(parts []string, op string) string {
	kept := parts[:0]
	for _, c := range parts {
		if c != "" { // "*" matches everything
			kept = append(kept, c)
		}
	}
	switch len(kept) {
	case 0:
		return ""
	case 1:
		return kept[0]
	}
	return "(" + strings.Join(kept, op) + ")"
}

func (p *searchParser) unary() (string, error) {
	if p.keyword("not") {
		p.pos++
		c, err := p.unary()
		if err != nil {
			return "", err
		}
		if c == "" {
			return "false", nil
		}
		// A missing field evaluates to null in SPL; coalesce treats it as false so `not` keeps
		// logs without the field, matching SLS search and ad hoc filters.
		return "not coalesce(" + c + ", false)", nil
	}
	t, ok := p.peek()
	if !ok {
		return "", userError("live tail: a condition is missing in the search")
	}
	if !t.quoted && t.text == "(" {
		p.pos++
		c, err := p.or()
		if err != nil {
			return "", err
		}
		if t, ok := p.peek(); !ok || t.quoted || t.text != ")" {
			return "", userError("live tail: missing ) in the search")
		}
		p.pos++
		if c == "" {
			return "", nil
		}
		return c, nil
	}
	return p.condition()
}

// condition reads `key: value`, `key > number`, `key in [a b)` or `*`.
func (p *searchParser) condition() (string, error) {
	if p.pos >= len(p.toks) {
		return "", userError("live tail: a condition is missing in the search")
	}
	t := p.toks[p.pos]
	p.pos++
	if !t.quoted && t.text == "*" {
		return "", nil
	}
	key := t.text
	next, ok := p.peek()
	switch {
	case ok && !next.quoted && (next.text == ":" || strings.HasPrefix(next.text, ":")):
		p.pos++
		if v := strings.TrimPrefix(next.text, ":"); v != "" {
			return tokenCondition(key, v, false)
		}
		return p.tokenMatch(key)
	case ok && !next.quoted && (next.text == ">" || next.text == ">=" || next.text == "<" || next.text == "<=" || next.text == "="):
		p.pos++
		v, ok := p.peek()
		if !ok || !finite(v.text) {
			return "", userError("live tail: %s %s needs a number", key, next.text)
		}
		p.pos++
		return fmt.Sprintf("cast(%s as double) %s %s", quoteIdentifier(key), next.text, v.text), nil
	case ok && !next.quoted && strings.EqualFold(next.text, "in"):
		p.pos++
		return p.rangeCondition(key)
	}
	if !t.quoted {
		// key:value written without a space; the key may contain colons itself (__tag__:_namespace_).
		if strings.HasSuffix(key, ":") {
			key = strings.TrimSuffix(key, ":")
			return p.tokenMatch(key)
		}
		if i := strings.LastIndexByte(key, ':'); i > 0 {
			return tokenCondition(key[:i], key[i+1:], false)
		}
	}
	return "", userError("live tail cannot search the word %q in all fields: write it as field: value, or use SPL (* | where ...)", t.text)
}

func (p *searchParser) tokenMatch(key string) (string, error) {
	v, ok := p.peek()
	if !ok || (!v.quoted && (v.text == ")" || v.text == "(")) {
		return "", userError("live tail: %s: needs a value", key)
	}
	p.pos++
	return tokenCondition(key, v.text, v.quoted)
}

// rangeCondition reads `[a b]`, `[a b)`, `(a b]` or `(a b)` after `key in`.
func (p *searchParser) rangeCondition(key string) (string, error) {
	if p.pos+3 >= len(p.toks) {
		return "", userError("live tail: %s in needs a range such as [1 10)", key)
	}
	open, lo, hi, closing := p.toks[p.pos], p.toks[p.pos+1], p.toks[p.pos+2], p.toks[p.pos+3]
	if (open.text != "[" && open.text != "(") || (closing.text != "]" && closing.text != ")") || !finite(lo.text) || !finite(hi.text) {
		return "", userError("live tail: %s in needs a range such as [1 10)", key)
	}
	p.pos += 4
	col := "cast(" + quoteIdentifier(key) + " as double)"
	loOp, hiOp := ">=", "<="
	if open.text == "(" {
		loOp = ">"
	}
	if closing.text == ")" {
		hiOp = "<"
	}
	return fmt.Sprintf("(%s %s %s and %s %s %s)", col, loOp, lo.text, col, hiOp, hi.text), nil
}

// searchDelimiters are the default token delimiters of SLS indexes, as a regex class body.
const searchDelimiters = `\s,'";=()\[\]{}?@&<>/:`

// tokenCondition matches value as SLS search does: whole tokens (or a phrase of tokens), ignoring
// case; `*` and `?` in an unquoted value are wildcards within a token. `key: *` means the field
// exists.
func tokenCondition(key, value string, quoted bool) (string, error) {
	col := quoteIdentifier(key)
	if !quoted && value == "*" {
		return col + " is not null", nil
	}
	var pat strings.Builder
	for _, r := range value {
		switch {
		case !quoted && r == '*':
			pat.WriteString(`[^` + searchDelimiters + `]*`)
		case !quoted && r == '?':
			pat.WriteString(`[^` + searchDelimiters + `]`)
		default:
			pat.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	re := `(?i)(^|[` + searchDelimiters + `])` + pat.String() + `($|[` + searchDelimiters + `])`
	return "regexp_like(" + col + ", " + splString(re) + ")", nil
}
