package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	sls "github.com/aliyun/aliyun-log-go-sdk"
	"github.com/grafana/grafana-plugin-sdk-go/backend"
	"github.com/grafana/grafana-plugin-sdk-go/backend/log"
	"github.com/grafana/grafana-plugin-sdk-go/data"
)

var _ backend.StreamHandler = (*datasource)(nil)

// Live tail (Explore's Live button) follows a logstore with SLS consumption: each shard is read
// with a cursor from the moment the stream starts (GetCursor, PullLogs with an SPL query that does
// the filtering), so new logs arrive in order, once, without the index's delay and without
// re-running a query. Grafana runs one stream per channel (tail/<hash of the query>) and shares it
// with every viewer of that query; the query travels in the subscription's data.
const tailPathPrefix = "tail/"

// How often each shard is read, and how often the shard list is refreshed (splits, merges).
var (
	tailInterval      = time.Second
	tailShardInterval = 30 * time.Second
)

const (
	// Log groups per PullLogs call. A cursor moves by whole pulls, so this bounds what one shard adds
	// to a tick: a collector's log group holds up to a few thousand logs.
	tailGroupsPerPull = 10
	// Once a tick has this many rows, the shards not read yet wait for the next tick, so a burst is
	// spread instead of dropped. A shard already read may take a tick past it.
	tailRowsPerTick = 1000
)

// tailRequest is the subscription data sent by the frontend.
type tailRequest struct {
	Query    string `json:"query"`
	Logstore string `json:"logstore"`
}

func (ds *datasource) tailRequest(raw json.RawMessage) (*tailRequest, string, error) {
	if ds.cfg == nil {
		return nil, "", userError("data source settings are invalid: %v", ds.cfgErr)
	}
	if !ds.cfg.LiveTail {
		return nil, "", userError("live tail is disabled in the data source settings")
	}
	req := &tailRequest{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, req); err != nil {
			return nil, "", userError("invalid live tail request: %v", err)
		}
	}
	if req.Logstore == "" {
		req.Logstore = ds.cfg.LogStore
	}
	if req.Logstore == "" {
		return nil, "", userError("no logstore: choose one in the query editor or set a default in the data source")
	}
	spl, err := tailSPL(req.Query, &ds.cfg.view)
	if err != nil {
		return nil, "", err
	}
	return req, spl, nil
}

func (ds *datasource) SubscribeStream(_ context.Context, req *backend.SubscribeStreamRequest) (*backend.SubscribeStreamResponse, error) {
	if !strings.HasPrefix(req.Path, tailPathPrefix) {
		return &backend.SubscribeStreamResponse{Status: backend.SubscribeStreamStatusNotFound}, nil
	}
	if _, _, err := ds.tailRequest(req.Data); err != nil {
		if ds.cfg != nil && !ds.cfg.LiveTail {
			return &backend.SubscribeStreamResponse{Status: backend.SubscribeStreamStatusPermissionDenied}, err
		}
		return nil, err
	}
	return &backend.SubscribeStreamResponse{Status: backend.SubscribeStreamStatusOK}, nil
}

func (ds *datasource) PublishStream(context.Context, *backend.PublishStreamRequest) (*backend.PublishStreamResponse, error) {
	return &backend.PublishStreamResponse{Status: backend.PublishStreamStatusPermissionDenied}, nil
}

func (ds *datasource) RunStream(ctx context.Context, req *backend.RunStreamRequest, sender *backend.StreamSender) error {
	treq, spl, err := ds.tailRequest(req.Data)
	if err != nil {
		return err
	}
	t := &tailer{ds: ds, logstore: treq.Logstore, spl: spl, cursors: map[int]*tailShard{}}
	logger := log.DefaultLogger.FromContext(ctx)
	logger.Debug("live tail started", "path", req.Path, "logstore", t.logstore, "spl", spl)
	if err := t.refreshShards(ctx, "end"); err != nil {
		return t.fail(sender, err)
	}
	tick := time.NewTicker(tailInterval)
	defer tick.Stop()
	lastShards := time.Now()
	for {
		select {
		case <-ctx.Done():
			logger.Debug("live tail stopped", "path", req.Path)
			return nil
		case <-tick.C:
		}
		if time.Since(lastShards) >= tailShardInterval {
			// New shards (a split) start empty: read them from the beginning.
			if err := t.refreshShards(ctx, "begin"); err != nil {
				logger.Warn("live tail: listing shards failed", "error", err)
			}
			lastShards = time.Now()
		}
		rows, keys, err := t.pull(ctx)
		if err != nil {
			if ctx.Err() != nil {
				logger.Debug("live tail stopped", "path", req.Path)
				return nil
			}
			if fatal(err) {
				return t.fail(sender, err)
			}
			logger.Warn("live tail: reading logs failed, retrying", "error", err)
		}
		if len(rows) == 0 {
			continue
		}
		frame, include := t.frame(rows, keys)
		if err := sender.SendFrame(frame, include); err != nil {
			return err
		}
	}
}

type tailShard struct {
	cursor   string
	readOnly bool
}

type tailer struct {
	ds        *datasource
	logstore  string
	spl       string
	cursors   map[int]*tailShard
	nextShard int // round-robin start index so a busy shard cannot starve higher-ID shards
	// columns are the frame's columns so far, in first-seen order: every frame of the stream carries
	// all of them, since Grafana drops the values of a column that a newer schema leaves out.
	columns []string
	types   map[string]data.FieldType
}

// refreshShards starts reading shards not seen yet from `from` ("end" when the stream starts,
// "begin" for shards created later) and marks shards that stopped taking writes.
func (t *tailer) refreshShards(ctx context.Context, from string) error {
	shards, err := call(ctx, func() ([]*sls.Shard, error) { return t.ds.client.ListShards(t.ds.cfg.Project, t.logstore) })
	if err != nil {
		return err
	}
	for _, s := range shards {
		if c, ok := t.cursors[s.ShardID]; ok {
			c.readOnly = !strings.EqualFold(s.Status, "readwrite")
			continue
		}
		cursor, err := call(ctx, func() (string, error) { return t.ds.client.GetCursor(t.ds.cfg.Project, t.logstore, s.ShardID, from) })
		if err != nil {
			return err
		}
		t.cursors[s.ShardID] = &tailShard{cursor: cursor, readOnly: !strings.EqualFold(s.Status, "readwrite")}
	}
	return nil
}

// pull reads what each shard received since the last call, up to tailRowsPerTick rows. A read-only
// shard (merged or split) is dropped once read to its end.
func (t *tailer) pull(ctx context.Context) ([]map[string]string, [][]string, error) {
	ids := make([]int, 0, len(t.cursors))
	for id := range t.cursors {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	if len(ids) > 1 {
		start := t.nextShard % len(ids)
		ids = append(ids[start:], ids[:start]...)
		t.nextShard = (start + 1) % len(ids)
	}
	var rows []map[string]string
	var keys [][]string
	var errs []error
	for _, id := range ids {
		if len(rows) >= tailRowsPerTick {
			break
		}
		sh := t.cursors[id]
		plr := &sls.PullLogRequest{Project: t.ds.cfg.Project, Logstore: t.logstore, ShardID: id, Cursor: sh.cursor,
			LogGroupMaxCount: tailGroupsPerPull, Query: t.spl}
		type pulled struct {
			groups *sls.LogGroupList
			meta   *sls.PullLogMeta
		}
		res, err := call(ctx, func() (pulled, error) {
			g, m, err := t.ds.client.PullLogsWithQuery(plr)
			return pulled{g, m}, err
		})
		if err != nil {
			errs = append(errs, fmt.Errorf("shard %d: %w", id, err))
			continue
		}
		r, k := tailRows(res.groups)
		rows, keys = append(rows, r...), append(keys, k...)
		if res.meta == nil || res.meta.NextCursor == "" || res.meta.NextCursor == sh.cursor {
			if sh.readOnly {
				delete(t.cursors, id)
			}
			continue
		}
		sh.cursor = res.meta.NextCursor
	}
	// Shards are read in turn, so order rows by time across them.
	if len(rows) > 1 {
		idx := make([]int, len(rows))
		for i := range idx {
			idx[i] = i
		}
		sort.SliceStable(idx, func(a, b int) bool { return tailRowTime(rows[idx[a]]) < tailRowTime(rows[idx[b]]) })
		sr, sk := make([]map[string]string, len(rows)), make([][]string, len(rows))
		for i, j := range idx {
			sr[i], sk[i] = rows[j], keys[j]
		}
		rows, keys = sr, sk
	}
	return rows, keys, errors.Join(errs...)
}

func tailRowTime(r map[string]string) int64 {
	s, _ := strconv.ParseInt(r["__time__"], 10, 64)
	ns, _ := strconv.ParseInt(r["__time_ns_part__"], 10, 64)
	return s*1e9 + ns
}

// tailRows turns consumed log groups into the rows GetLogs returns: the log's fields, __time__ and
// __time_ns_part__, __topic__, __source__ and the group's tags as __tag__:<key>. keys keeps the
// field order of each log, which the log line follows.
func tailRows(groups *sls.LogGroupList) ([]map[string]string, [][]string) {
	if groups == nil {
		return nil, nil
	}
	var rows []map[string]string
	var keys [][]string
	for _, g := range groups.GetLogGroups() {
		for _, l := range g.GetLogs() {
			row := make(map[string]string, len(l.GetContents())+len(g.GetLogTags())+4)
			k := make([]string, 0, len(l.GetContents())+len(g.GetLogTags())+4)
			for _, c := range l.GetContents() {
				if _, dup := row[c.GetKey()]; !dup {
					k = append(k, c.GetKey())
				}
				row[c.GetKey()] = c.GetValue()
			}
			meta := []struct{ key, value string }{
				{"__time__", strconv.FormatUint(uint64(l.GetTime()), 10)},
				{"__topic__", g.GetTopic()},
				{"__source__", g.GetSource()},
			}
			if l.TimeNs != nil {
				meta = append(meta, struct{ key, value string }{"__time_ns_part__", strconv.FormatUint(uint64(l.GetTimeNs()), 10)})
			}
			for _, tag := range g.GetLogTags() {
				meta = append(meta, struct{ key, value string }{"__tag__:" + tag.GetKey(), tag.GetValue()})
			}
			for _, m := range meta {
				if _, dup := row[m.key]; !dup {
					k = append(k, m.key)
				}
				row[m.key] = m.value
			}
			rows = append(rows, row)
			keys = append(keys, k)
		}
	}
	return rows, keys
}

// frame builds the logs frame of new rows with the data source's field rules and line, then lines
// its columns up with the stream's: columns seen before and missing now are sent empty, new ones are
// appended. The schema, which carries the filter descriptors of every column for ➕ / ➖, is sent
// only when columns were added.
func (t *tailer) frame(rows []map[string]string, keys [][]string) (*data.Frame, data.FrameInclude) {
	f, produced := buildLogsFrame(rows, keys, &t.ds.cfg.view)
	if t.types == nil {
		t.types = map[string]data.FieldType{}
	}
	byName := make(map[string]*data.Field, len(f.Fields))
	added := false
	for _, fl := range f.Fields {
		byName[fl.Name] = fl
		if _, seen := t.types[fl.Name]; !seen {
			t.types[fl.Name] = fl.Type()
			t.columns = append(t.columns, fl.Name)
			added = true
		}
	}
	out := data.NewFrame(f.Name)
	out.Meta = f.Meta
	n := len(rows)
	for _, name := range t.columns {
		fl := byName[name]
		if fl == nil || fl.Type() != t.types[name] {
			fl = data.NewFieldFromFieldType(t.types[name], n)
			fl.Name = name
		}
		out.Fields = append(out.Fields, fl)
	}
	if !added {
		t.ds.learnFields(t.logstore, produced)
		return out, data.IncludeDataOnly
	}
	// The descriptors travel with the schema. From the cached catalog only: a tick does not wait for
	// SLS. Fields the rules produced in earlier batches stay described through what was learned.
	t.ds.describeFilters(t.logstore, out, produced, t.ds.cachedCatalog(t.logstore))
	return out, data.IncludeAll
}

// fatal reports errors that retrying cannot fix: permissions, a missing logstore, an invalid SPL.
func fatal(err error) bool {
	var se *sls.Error
	if errors.As(err, &se) {
		return se.HTTPCode == 400 || se.HTTPCode == 401 || se.HTTPCode == 403 || se.HTTPCode == 404
	}
	return false
}

// fail shows the error in Explore as a notice on an empty frame, then ends the stream.
func (t *tailer) fail(sender *backend.StreamSender, err error) error {
	msg := errorText(err)
	frame := data.NewFrame("logs")
	frame.Meta = &data.FrameMeta{PreferredVisualization: data.VisTypeLogs, Notices: []data.Notice{{
		Severity: data.NoticeSeverityError,
		Text:     "Live tail stopped: " + msg + liveTailPermissionHint(err),
	}}}
	_ = sender.SendFrame(frame, data.IncludeAll)
	return err
}

func liveTailPermissionHint(err error) string {
	if permissionDenied(err) {
		return " (live tail needs log:ListShards and log:GetCursorOrData on the logstore)"
	}
	return ""
}
