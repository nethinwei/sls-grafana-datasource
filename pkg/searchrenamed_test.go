package main

import "testing"

func TestSearchRenamed(t *testing.T) {
	rules := append(append([]fieldRule{}, defaultFieldRules...),
		fieldRule{Type: "rename", From: "__tag__:_container_name_", To: "service"},
		fieldRule{Type: "rename", From: "__tag__:__host_ip__", To: "host"},
		fieldRule{Type: "rename", From: "__tag__:__hostname__", To: "host.name"},
		// Swapped names: the log's own lane is shown as req_lane, the namespace as lane.
		fieldRule{Type: "rename", From: "lane", To: "req_lane"},
		fieldRule{Type: "rename", From: "__tag__:_namespace_", To: "lane"},
	)
	v := testView(rules, nil, true)
	cases := []struct{ name, in, want string }{
		{"field condition", "service: api", "__tag__:_container_name_: api"},
		{"no space before value", "service:api and level: ERROR", "__tag__:_container_name_:api and level: ERROR"},
		{"SQL keeps SLS names", "service: api | select service, count(*) as n group by service",
			"__tag__:_container_name_: api | select service, count(*) as n group by service"},
		{"negation and parentheses", "not service: a and (host: 10.0.0.1 or host.name: web-1)",
			`not __tag__:_container_name_: a and (__tag__:__host_ip__: 10.0.0.1 or __tag__:__hostname__: web-1)`},
		{"comparison and in", "host >= 1 and service in [a b]", "__tag__:__host_ip__ >= 1 and __tag__:_container_name_ in [a b]"},
		{"swapped names resolve once", "lane: base and req_lane: feat-x", "__tag__:_namespace_: base and lane: feat-x"},
		{"full-text word is not a field", "service and timeout", "service and timeout"},
		{"value is not a field", "msg: service", "msg: service"},
		{"part of a longer name", "myservice: a and service_name: b", "myservice: a and service_name: b"},
		{"quoted text", `msg: "service: api" and content: "a \" service: b"`, `msg: "service: api" and content: "a \" service: b"`},
		{"SLS name with a colon", "__tag__:_container_name_: api", "__tag__:_container_name_: api"},
		{"match all", "*", "*"},
	}
	for _, c := range cases {
		if got := searchRenamed(c.in, v); got != c.want {
			t.Errorf("%s: searchRenamed(%q)\n got %q\nwant %q", c.name, c.in, got, c.want)
		}
	}
}

func TestSearchRenamedWithoutRenames(t *testing.T) {
	v := testView(nil, nil, true)
	if q := "service: api | select 1"; searchRenamed(q, v) != q {
		t.Errorf("changed a query without renames: %q", searchRenamed(q, v))
	}
}
