package main

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Dashboard ad hoc filters arrive with the query (adhocFilters) and are translated here, where the
// field catalog is at hand:
//
//   - a field renamed by the rules is filtered under its SLS name;
//   - an indexed field (or one whose index is unknown) becomes an SLS search condition, which uses
//     the index and is cheap;
//   - a field without an index becomes an SPL `| where` clause, which scans the logs but works;
//   - a field produced by other rules (extract, template, ...) only exists in Grafana and is skipped
//     with a notice, as is a non-indexed field in an SQL statement (SPL cannot precede SQL).
type adhocFilter struct {
	Key      string   `json:"key"`
	Operator string   `json:"operator"`
	Value    string   `json:"value"`
	Values   []string `json:"values"`
}

// applyAdhocFilters returns the statement with the filters added and a notice for each filter that
// could not be applied. cat may be nil (catalog unavailable): every field is then assumed indexed.
func applyAdhocFilters(query string, filters []adhocFilter, view *logsView, cat *catalog, learned learnedFields) (string, []string) {
	if len(filters) == 0 {
		return query, nil
	}
	sqlStatement := isSQL(query)
	var search, where, skipped []string
	for _, f := range filters {
		target, ok := filterTarget(f.Key, view, cat, learned)
		if !ok {
			skipped = append(skipped, fmt.Sprintf("%s is produced by a field rule and cannot be filtered in SLS", f.Key))
			continue
		}
		if target.indexed {
			if c := searchCondition(target.name, target.typ, f); c != "" {
				search = append(search, c)
				continue
			}
			if sqlStatement {
				skipped = append(skipped, fmt.Sprintf("%s %s %s cannot be expressed in SLS search", f.Key, f.Operator, f.Value))
				continue
			}
		} else if sqlStatement {
			skipped = append(skipped, fmt.Sprintf("%s has no index and cannot be filtered in an SQL statement", f.Key))
			continue
		}
		if c := whereCondition(target.expr, f); c != "" {
			where = append(where, c)
		} else {
			skipped = append(skipped, fmt.Sprintf("operator %s is not supported", f.Operator))
		}
	}
	if len(search) > 0 {
		query = addSearchCondition(query, strings.Join(search, " and "))
	}
	if len(where) > 0 {
		query += " | where " + strings.Join(where, " and ")
	}
	return query, skipped
}

// filterField is how SLS reaches a field shown in Grafana.
type filterField struct {
	name    string // SLS field for search; empty for flattened JSON fields
	expr    string // SPL expression for where: the quoted field, or json_extract_scalar(...)
	indexed bool   // search works
	typ     string // index type (text, long, double, json), "" when unknown
}

// learnedFields reports what recent query results said about a field the catalog does not know:
// known with an SPL expression (flattened JSON), or known without one (exists only in Grafana).
type learnedFields func(name string) (expr string, known bool)

// filterTarget returns how SLS reaches a field shown in Grafana; ok is false for fields that exist
// only in Grafana. Flattened JSON fields seen in results come first (their expression reads both
// storages); then the catalog (index and sample); then what results said about fields the rules
// produced; then the rules' renames, with fields assumed indexed.
func filterTarget(key string, view *logsView, cat *catalog, learned learnedFields) (filterField, bool) {
	if key == "detected_level" { // Grafana's name for the level of a log row
		key = view.levelField
	}
	field := func(name string, indexed bool) (filterField, bool) {
		return filterField{name: name, expr: quoteIdentifier(name), indexed: indexed}, true
	}
	// A field that results produced by flattening JSON may also be a real field of other logs of the
	// logstore (order_id at the top level in some services, inside order in others): its
	// expression, coalesce("order_id", json_extract_scalar("order", ...)), matches both.
	if learned != nil {
		if expr, known := learned(key); known && expr != "" {
			return filterField{expr: expr}, true
		}
	}
	if cat != nil {
		if cf, found := cat.byName(key); found {
			switch {
			case cf.SLSName != "":
				ff, ok := field(cf.SLSName, cf.Indexed == nil || *cf.Indexed)
				ff.typ = cf.Type
				return ff, ok
			case cf.Expr != "":
				return filterField{expr: cf.Expr}, true
			}
			return filterField{}, false
		}
	}
	if learned != nil {
		if expr, known := learned(key); known {
			return filterField{expr: expr}, expr != ""
		}
	}
	if view.derived[key] {
		return filterField{}, false
	}
	if sls, renamed := view.slsNames[key]; renamed {
		return field(sls, true)
	}
	return field(key, true)
}

func quoteSearchValue(v string) string {
	return `"` + strings.ReplaceAll(strings.ReplaceAll(v, `\`, `\\`), `"`, `\"`) + `"`
}

func filterValues(f adhocFilter) []string {
	if len(f.Values) > 0 {
		return f.Values
	}
	return []string{f.Value}
}

// searchCondition expresses a filter in SLS search syntax; "" when it cannot.
var plainSearchKey = regexp.MustCompile(`^[\w.@:-]+$`)

// searchKey writes a field name for SLS search, quoting names with other characters (spaces, ...).
func searchKey(key string) string {
	if plainSearchKey.MatchString(key) {
		return key
	}
	return quoteSearchValue(key)
}

func searchCondition(key, typ string, f adhocFilter) string {
	key = searchKey(key)
	eq := func(v string) string { return key + ": " + quoteSearchValue(v) }
	switch f.Operator {
	case "=":
		return eq(f.Value)
	case "!=":
		return "not " + eq(f.Value)
	case "=|", "!=|":
		values := filterValues(f)
		parts := make([]string, len(values))
		for i, v := range values {
			parts[i] = eq(v)
		}
		if f.Operator == "!=|" {
			return "not " + strings.Join(parts, " and not ")
		}
		if len(parts) == 1 {
			return parts[0]
		}
		return "(" + strings.Join(parts, " or ") + ")"
	case "<", ">", "<=", ">=":
		// Range search only works on long and double indexes; on text it would turn into a full-text
		// search for the number. Unknown types (no index information) are assumed numeric.
		if finite(f.Value) && (typ == "" || typ == "long" || typ == "double") {
			return key + " " + f.Operator + " " + f.Value
		}
	}
	// Regexes are not translated to search wildcards: fuzzy search samples at most 100 terms and does
	// not work on long and double fields. A where clause with regexp_like takes over.
	return ""
}

func splString(v string) string { return "'" + strings.ReplaceAll(v, "'", "''") + "'" }

// whereCondition expresses a filter as an SPL where condition on col (a quoted field or an
// expression); "" when it cannot.
//
// A missing field is null in SPL, which no comparison matches; negative operators compare it as
// "" so that, as in Loki, logs without the field pass `!=`.
func whereCondition(col string, f adhocFilter) string {
	switch f.Operator {
	case "!=", "!=|", "!~":
		col = "coalesce(" + col + ", '')"
	}
	switch f.Operator {
	case "=", "!=":
		return col + " " + f.Operator + " " + splString(f.Value)
	case "=|", "!=|":
		values := filterValues(f)
		quoted := make([]string, len(values))
		for i, v := range values {
			quoted[i] = splString(v)
		}
		op := " in "
		if f.Operator == "!=|" {
			op = " not in "
		}
		return col + op + "(" + strings.Join(quoted, ", ") + ")"
	case "=~", "!~":
		// Anchored, as Grafana's and Loki's regex matchers match the whole value.
		cond := "regexp_like(" + col + ", " + splString("^(?:"+f.Value+")$") + ")"
		if f.Operator == "!~" {
			return "not " + cond
		}
		return cond
	case "<", ">", "<=", ">=":
		if finite(f.Value) {
			return "cast(" + col + " as double) " + f.Operator + " " + f.Value
		}
	}
	return ""
}

// splitStatement splits "search | rest" at the first pipe outside quotes. Only double quotes quote
// in SLS search; a single quote is an ordinary character there (msg: it's).
func splitStatement(q string) (search, rest string) {
	var quote byte
	for i := 0; i < len(q); i++ {
		c := q[i]
		switch {
		case quote != 0:
			if c == '\\' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '"':
			quote = c
		case c == '|':
			return strings.TrimSpace(q[:i]), q[i:]
		}
	}
	return strings.TrimSpace(q), ""
}

// addSearchCondition appends a condition to the search part with "and", wrapping a search that
// has a top-level "or" so the condition applies to all of it.
func addSearchCondition(query, cond string) string {
	search, rest := splitStatement(query)
	switch {
	case search == "" || search == "*":
		search = cond
	case hasTopLevelOr(search):
		search = "(" + search + ") and " + cond
	default:
		search = search + " and " + cond
	}
	if rest == "" {
		return search
	}
	return search + " " + rest
}

func hasTopLevelOr(s string) bool {
	depth := 0
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == '\\' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '"':
			quote = c
		case c == '(':
			depth++
		case c == ')':
			depth--
		case depth == 0 && i+4 <= len(s) && isSpace(c) && strings.EqualFold(s[i+1:i+3], "or") && isSpace(s[i+3]):
			return true
		}
	}
	return false
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

// finite reports whether v is a finite number (ParseFloat also accepts Inf and NaN).
func finite(v string) bool {
	f, err := strconv.ParseFloat(v, 64)
	return err == nil && !math.IsInf(f, 0) && !math.IsNaN(f)
}

// searchRenamed writes the fields renamed by the rules under their SLS names in the search part of
// a statement, so a query can use the names shown in Grafana: with `__tag__:_container_name_`
// renamed to service, `service: api and level: ERROR | select ...` runs as
// `__tag__:_container_name_: api and level: ERROR | select ...`. A field name is a word at the
// start of the search or after a space or parenthesis, followed by `:`, a comparison (`>`, `<`,
// `=`) or ` in [`/` in (`; quoted text is left alone. Each name is replaced once, so renames that
// swap names (lane → req_lane, __tag__:_namespace_ → lane) resolve as configured. The SQL and SPL
// after the first pipe keep SLS names.
func searchRenamed(query string, view *logsView) string {
	if len(view.slsNames) == 0 {
		return query
	}
	search, rest := splitStatement(query)
	var out strings.Builder
	changed := false
	var quote byte
	for i := 0; i < len(search); {
		c := search[i]
		switch {
		case quote != 0:
			if c == '\\' && i+1 < len(search) {
				out.WriteByte(c)
				i++
			} else if c == quote {
				quote = 0
			}
			out.WriteByte(search[i])
			i++
			continue
		case c == '"':
			quote = c
			out.WriteByte(c)
			i++
			continue
		case !isFieldChar(c) || (i > 0 && !isWordBoundary(search[i-1])):
			out.WriteByte(c)
			i++
			continue
		}
		j := i
		for j < len(search) && isFieldChar(search[j]) {
			j++
		}
		name := search[i:j]
		if sls, renamed := view.slsNames[name]; renamed && isFieldCondition(search[j:]) {
			out.WriteString(searchKey(sls))
			changed = true
		} else {
			out.WriteString(name)
		}
		i = j
	}
	if !changed {
		return query
	}
	if rest == "" {
		return out.String()
	}
	return out.String() + " " + rest
}

// isFieldChar reports characters of a field name in search; `:` ends the name (it separates the
// name from the value), so a name with a colon (__tag__:...) is never taken for a renamed field.
func isFieldChar(c byte) bool {
	return c == '_' || c == '.' || c == '@' || c == '-' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func isWordBoundary(c byte) bool { return isSpace(c) || c == '(' || c == ')' }

var fieldConditionStart = regexp.MustCompile(`(?i)^\s*(:|>|<|=|in\s*[\[(])`)

// isFieldCondition reports whether the text after a word makes the word a field name.
func isFieldCondition(after string) bool {
	return fieldConditionStart.MatchString(after)
}
