package main

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	sls "github.com/aliyun/aliyun-log-go-sdk"
)

// The field catalog is the single description of the fields a user sees for a logstore: SLS index
// information combined with what the field rules do. Completion, the field browser, query
// diagnostics, field filters and dashboard filters all read it, so they agree with each other and
// with the rules, and none of them repeats the rules' logic.

type catalogField struct {
	Name string `json:"name"`           // name shown in Grafana
	Type string `json:"type,omitempty"` // text, long, double, json (from the index)
	// Indexed reports whether `field: value` search works on the field; nil when unknown (the
	// AccessKey cannot read the index).
	Indexed *bool `json:"indexed,omitempty"`
	// Stats reports whether SQL statistics are enabled (SQL, group by, value suggestions).
	Stats *bool `json:"stats,omitempty"`
	// SLSName is the field to write in SLS statements; empty for fields produced by rules, which
	// only exist in Grafana and cannot be filtered on.
	SLSName string `json:"slsName,omitempty"`
	// Rule is the rule type that produced or renamed the field.
	Rule string `json:"rule,omitempty"`
	// Expr is the SPL expression reading a flattened JSON field (no SLSName), for where filters.
	Expr string `json:"expr,omitempty"`
}

type catalog struct {
	Fields []catalogField `json:"fields"` // sorted by Name
	// IndexKnown is false when the index could not be read; fields then come from sample logs and
	// Indexed / Stats are unknown.
	IndexKnown bool `json:"indexKnown"`
}

// byName returns the field shown under name, by binary search: Fields is sorted by name (see result).
func (c *catalog) byName(name string) (catalogField, bool) {
	i := sort.Search(len(c.Fields), func(i int) bool { return c.Fields[i].Name >= name })
	if i < len(c.Fields) && c.Fields[i].Name == name {
		return c.Fields[i], true
	}
	return catalogField{}, false
}

// catalogBuilder applies the rules' describe to the base fields.
type catalogBuilder struct {
	timeField string
	fields    map[string]*catalogField
	// discovered is the rule type credited with fields that only show up when the rules run on
	// sample logs (flattened JSON); empty when no rule produces such fields.
	discovered string
}

func newCatalogBuilder(timeField string) *catalogBuilder {
	return &catalogBuilder{timeField: timeField, fields: map[string]*catalogField{}}
}

func (c *catalogBuilder) rename(from, to string) {
	src := c.fields[from]
	delete(c.fields, from)
	if _, own := c.fields[to]; own {
		return // the log's own field under the target name wins, as in renameRule.apply
	}
	f := catalogField{Name: to, SLSName: from, Rule: "rename"}
	if src != nil {
		f.Type, f.Indexed, f.Stats, f.SLSName = src.Type, src.Indexed, src.Stats, src.SLSName
	}
	c.fields[to] = &f
}

func (c *catalogBuilder) remove(name string) {
	delete(c.fields, name)
}

// derive records a field produced by a rule. A rule writing into a field the logs already have
// (a default for an indexed field) leaves it an SLS field, still searchable and filterable.
func (c *catalogBuilder) derive(name, ruleType string) {
	if f, ok := c.fields[name]; ok && f.SLSName != "" {
		return
	}
	c.fields[name] = &catalogField{Name: name, Rule: ruleType}
}

// discover asks buildCatalog to add the fields the rules produce on sample logs.
func (c *catalogBuilder) discover(ruleType string) { c.discovered = ruleType }

func (c *catalogBuilder) result(indexKnown bool) *catalog {
	out := &catalog{IndexKnown: indexKnown, Fields: make([]catalogField, 0, len(c.fields))}
	for _, f := range c.fields {
		out.Fields = append(out.Fields, *f)
	}
	sort.Slice(out.Fields, func(a, b int) bool { return out.Fields[a].Name < out.Fields[b].Name })
	return out
}

// buildCatalog combines index keys (nil when the index cannot be read) with keys seen in sample
// logs, then applies the rules.
func buildCatalog(index *sls.Index, sample []map[string]string, view *logsView) *catalog {
	c := newCatalogBuilder(view.timeField)
	yes, no := true, false
	if index != nil {
		for name, k := range index.Keys {
			stats := k.DocValue
			c.fields[name] = &catalogField{Name: name, Type: k.Type, Indexed: &yes, Stats: &stats, SLSName: name}
			for sub, jk := range k.JsonKeys {
				if jk != nil {
					stats := jk.DocValue
					n := name + "." + sub
					c.fields[n] = &catalogField{Name: n, Type: jk.Type, Indexed: &yes, Stats: &stats, SLSName: n}
				}
			}
		}
	}
	for _, l := range sample {
		for name := range l {
			if _, ok := c.fields[name]; ok {
				continue
			}
			f := &catalogField{Name: name, SLSName: name}
			if index != nil {
				// SLS meta fields (__tag__:*, __source__, __topic__) are searchable without a field
				// index; other fields missing from the index are not.
				if strings.HasPrefix(name, "__") {
					f.Indexed = &yes
				} else {
					f.Indexed, f.Stats = &no, &no
				}
			}
			c.fields[name] = f
		}
	}
	for _, r := range view.rules {
		r.describe(c)
	}
	if c.discovered != "" && len(sample) > 0 {
		_, run := view.table(sample)
		for name := range run.flattened {
			if _, known := c.fields[name]; !known {
				c.fields[name] = &catalogField{Name: name, Rule: c.discovered, Expr: view.fieldExpr(name, run)}
			}
		}
	}
	return c.result(index != nil)
}

// ---------- cache ----------

const (
	catalogTTL        = 5 * time.Minute
	catalogPartialTTL = 30 * time.Second
	catalogFetchLimit = 20 * time.Second
)

type catalogCall struct {
	done chan struct{}
	c    *catalog
	err  error
}

type catalogCache struct {
	mu       sync.Mutex
	entries  map[string]catalogEntry
	inflight map[string]*catalogCall
}

func (c *catalogCache) forget(logstore string) {
	c.mu.Lock()
	delete(c.entries, logstore)
	c.mu.Unlock()
}

type catalogEntry struct {
	at time.Time
	c  *catalog
}

// catalog returns the field catalog of a logstore, from cache when fresh. Reading the index and a
// sample of the last 15 minutes takes two SLS requests, made at most once per TTL and logstore;
// concurrent callers for the same logstore share one in-flight fetch.
func (ds *datasource) catalog(ctx context.Context, logstore string) (*catalog, error) {
	ds.catalogs.mu.Lock()
	if e, ok := ds.catalogs.entries[logstore]; ok && time.Since(e.at) < catalogTTL {
		ds.catalogs.mu.Unlock()
		return e.c, nil
	}
	if fc, ok := ds.catalogs.inflight[logstore]; ok {
		ds.catalogs.mu.Unlock()
		select {
		case <-fc.done:
			return fc.c, fc.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	fc := &catalogCall{done: make(chan struct{})}
	if ds.catalogs.inflight == nil {
		ds.catalogs.inflight = map[string]*catalogCall{}
	}
	ds.catalogs.inflight[logstore] = fc
	ds.catalogs.mu.Unlock()

	go func() {
		defer func() {
			ds.catalogs.mu.Lock()
			if ds.catalogs.inflight[logstore] == fc {
				delete(ds.catalogs.inflight, logstore)
			}
			ds.catalogs.mu.Unlock()
			close(fc.done)
		}()
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), catalogFetchLimit)
		defer cancel()
		fc.c, fc.err = ds.fetchCatalog(fetchCtx, logstore)
	}()

	select {
	case <-fc.done:
		return fc.c, fc.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (ds *datasource) fetchCatalog(ctx context.Context, logstore string) (*catalog, error) {
	var index *sls.Index
	var sample []map[string]string
	var indexErr, sampleErr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		index, indexErr = call(ctx, func() (*sls.Index, error) { return ds.client.GetIndex(ds.cfg.Project, logstore) })
	}()
	go func() {
		defer wg.Done()
		sample, sampleErr = ds.sample(ctx, logstore, "*", 0, 0)
	}()
	wg.Wait()
	if indexErr != nil && sampleErr != nil {
		return nil, indexErr
	}
	if indexErr != nil {
		index = nil
	}
	c := buildCatalog(index, sample, &ds.cfg.view)

	// A catalog built without the sample (a transient failure) is retried soon; a missing index
	// permission does not change, so that one is kept for the full TTL.
	at := time.Now()
	if sampleErr != nil {
		at = at.Add(catalogPartialTTL - catalogTTL)
	}
	ds.catalogs.mu.Lock()
	if ds.catalogs.entries == nil {
		ds.catalogs.entries = map[string]catalogEntry{}
	}
	ds.catalogs.entries[logstore] = catalogEntry{at, c}
	ds.catalogs.mu.Unlock()
	return c, nil
}
