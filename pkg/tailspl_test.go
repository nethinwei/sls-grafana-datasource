package main

import (
	"strings"
	"testing"
)

func TestSearchToSPL(t *testing.T) {
	tok := func(key, pat string) string {
		return `regexp_like("` + key + `", '(?i)(^|[` + searchDelimiters + `])` + pat + `($|[` + searchDelimiters + `])')`
	}
	cases := []struct{ name, in, want string }{
		{"match all", "*", ""},
		{"empty", "", ""},
		{"field", "level: ERROR", tok("level", "ERROR")},
		{"no space", "level:ERROR", tok("level", "ERROR")},
		{"tag key with colons", "__tag__:_container_name_: api", tok("__tag__:_container_name_", "api")},
		{"tag key without space", "__tag__:_container_name_:api", tok("__tag__:_container_name_", "api")},
		{"implicit and", "level: ERROR service_name: api",
			"(" + tok("level", "ERROR") + " and " + tok("service_name", "api") + ")"},
		{"or with parentheses and not", "(level: ERROR or level: WARN) and not msg: retry",
			"((" + tok("level", "ERROR") + " or " + tok("level", "WARN") + ") and not coalesce(" + tok("msg", "retry") + ", false))"},
		{"quoted phrase", `msg: "db: error"`, tok("msg", `db: error`)},
		{"wildcard", "msg: time*", tok("msg", `time[^`+searchDelimiters+`]*`)},
		{"regex characters are literal", "path: /v1/a.b", tok("path", `/v1/a\.b`)},
		{"single quote", "msg: it's", `regexp_like("msg", '(?i)(^|[` + strings.ReplaceAll(searchDelimiters, "'", "''") + `])it''s($|[` + strings.ReplaceAll(searchDelimiters, "'", "''") + `])')`},
		{"field exists", "trace_id: *", `"trace_id" is not null`},
		{"comparison", "cost_ms >= 100", `cast("cost_ms" as double) >= 100`},
		{"range", "status in [200 300)", `(cast("status" as double) >= 200 and cast("status" as double) < 300)`},
		{"star and condition", "* and level: ERROR", tok("level", "ERROR")},
		{"star or condition matches all", "* or level: ERROR", ""},
		{"condition or star matches all", "level: ERROR or *", ""},
		{"colon field comparison", "__tag__:_code_ >= 400", `cast("__tag__:_code_" as double) >= 400`},
		{"colon field range", "__tag__:_port_ in [8000 9000)", `(cast("__tag__:_port_" as double) >= 8000 and cast("__tag__:_port_" as double) < 9000)`},
	}
	for _, c := range cases {
		got, err := searchToSPL(c.in)
		if err != nil {
			t.Errorf("%s: searchToSPL(%q): %v", c.name, c.in, err)
			continue
		}
		// The single-quote case escapes the delimiter class too; compare after the same escaping.
		want := c.want
		if c.name != "single quote" {
			want = strings.ReplaceAll(want, `[`+searchDelimiters+`]`, `[`+strings.ReplaceAll(searchDelimiters, "'", "''")+`]`)
			want = strings.ReplaceAll(want, `[^`+searchDelimiters+`]`, `[^`+strings.ReplaceAll(searchDelimiters, "'", "''")+`]`)
		}
		if got != want {
			t.Errorf("%s: searchToSPL(%q)\n got %s\nwant %s", c.name, c.in, got, want)
		}
	}
}

func TestSearchToSPLErrors(t *testing.T) {
	for _, in := range []string{"timeout", "level: ERROR and timeout", "level:", "(level: ERROR", `msg: "open`, "cost > abc", "status in [1 x)", "not", "level: ERROR and not"} {
		if got, err := searchToSPL(in); err == nil {
			t.Errorf("searchToSPL(%q) = %q, want an error", in, got)
		}
	}
}

func TestTailSPL(t *testing.T) {
	view := testView(append(append([]fieldRule{}, defaultFieldRules...),
		fieldRule{Type: "rename", From: "__tag__:_container_name_", To: "service"}), nil, true)
	got, err := tailSPL("service: api | where cast(cost as bigint) > 10", view)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, `* | where regexp_like("__tag__:_container_name_", `) || !strings.HasSuffix(got, ` | where cast(cost as bigint) > 10`) {
		t.Errorf("tailSPL = %s", got)
	}
	if got, err := tailSPL("", view); err != nil || got != "" {
		t.Errorf("tailSPL(\"\") = %q, %v", got, err)
	}
	if _, err := tailSPL("* | select count(*)", view); err == nil {
		t.Error("tailSPL accepted SQL")
	}
}
