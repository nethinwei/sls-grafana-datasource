package main

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	sls "github.com/aliyun/aliyun-log-go-sdk"
	"github.com/grafana/grafana-plugin-sdk-go/backend"
	"github.com/grafana/grafana-plugin-sdk-go/data"
)

// fakeTail serves the consumption API: each shard returns its batches one PullLogs call at a time;
// the cursor is the index of the next batch.
type fakeTail struct {
	sls.ClientInterface
	mu      sync.Mutex
	shards  map[int][]*sls.LogGroupList
	queries []string
	pullErr error
}

func (f *fakeTail) ListShards(_, _ string) ([]*sls.Shard, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*sls.Shard
	for id := range f.shards {
		out = append(out, &sls.Shard{ShardID: id, Status: "readwrite"})
	}
	return out, nil
}

func (f *fakeTail) GetCursor(_, _ string, _ int, from string) (string, error) {
	if from != "end" && from != "begin" {
		return "", &sls.Error{HTTPCode: 400, Code: "InvalidParameter"}
	}
	return "0", nil
}

func (f *fakeTail) PullLogsWithQuery(plr *sls.PullLogRequest) (*sls.LogGroupList, *sls.PullLogMeta, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, plr.Query)
	if f.pullErr != nil {
		return nil, nil, f.pullErr
	}
	i := 0
	for _, c := range plr.Cursor {
		i = i*10 + int(c-'0')
	}
	batches := f.shards[plr.ShardID]
	if i >= len(batches) {
		return &sls.LogGroupList{}, &sls.PullLogMeta{NextCursor: plr.Cursor}, nil
	}
	return batches[i], &sls.PullLogMeta{NextCursor: string(rune('0' + i + 1))}, nil
}

func logGroup(tags map[string]string, logs ...map[string]string) *sls.LogGroupList {
	g := &sls.LogGroup{Topic: ptr(""), Source: ptr("10.0.0.1")}
	for k, v := range tags {
		g.LogTags = append(g.LogTags, &sls.LogTag{Key: ptr(k), Value: ptr(v)})
	}
	for _, l := range logs {
		lg := &sls.Log{Time: ptr[uint32](1700000000), TimeNs: ptr[uint32](5)}
		for _, k := range []string{"level", "msg", "detail"} {
			if v, ok := l[k]; ok {
				lg.Contents = append(lg.Contents, &sls.LogContent{Key: ptr(k), Value: ptr(v)})
			}
		}
		g.Logs = append(g.Logs, lg)
	}
	return &sls.LogGroupList{LogGroups: []*sls.LogGroup{g}}
}

type packets struct {
	mu   sync.Mutex
	sent []*backend.StreamPacket
}

func (p *packets) Send(pk *backend.StreamPacket) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sent = append(p.sent, pk)
	return nil
}

// packet is a stream packet as Grafana receives it: the schema only when it changed, then the data.
type packet struct {
	Schema *struct {
		Fields []struct {
			Name string `json:"name"`
		} `json:"fields"`
		Meta *data.FrameMeta `json:"meta"`
	} `json:"schema"`
	Data *struct {
		Values [][]any `json:"values"`
	} `json:"data"`
}

func (p *packets) decoded(t *testing.T) []packet {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []packet
	for _, pk := range p.sent {
		var d packet
		if err := json.Unmarshal(pk.Data, &d); err != nil {
			t.Fatal(err)
		}
		out = append(out, d)
	}
	return out
}

func (d packet) rows() int {
	if d.Data == nil || len(d.Data.Values) == 0 {
		return 0
	}
	return len(d.Data.Values[0])
}

func tailDatasource(client sls.ClientInterface, live bool) *datasource {
	view := *testView(append(append([]fieldRule{}, defaultFieldRules...),
		fieldRule{Type: "rename", From: "__tag__:_container_name_", To: "service"}), []string{"service", "msg"}, true)
	return &datasource{cfg: &settings{Project: "p", LogStore: "ls", LiveTail: live, view: view}, client: client}
}

func TestTailRows(t *testing.T) {
	rows, keys := tailRows(logGroup(map[string]string{"_container_name_": "api"}, map[string]string{"level": "INFO", "msg": "a"}))
	if len(rows) != 1 {
		t.Fatalf("rows = %v", rows)
	}
	r := rows[0]
	if r["__time__"] != "1700000000" || r["__time_ns_part__"] != "5" || r["__tag__:_container_name_"] != "api" || r["msg"] != "a" || r["__source__"] != "10.0.0.1" {
		t.Errorf("row = %v", r)
	}
	if strings.Join(keys[0][:2], ",") != "level,msg" {
		t.Errorf("keys = %v, want the log's own fields first, in order", keys[0])
	}
}

func TestSubscribeStream(t *testing.T) {
	ds := tailDatasource(&fakeTail{}, true)
	ok := func(path, data string) (*backend.SubscribeStreamResponse, error) {
		return ds.SubscribeStream(context.Background(), &backend.SubscribeStreamRequest{Path: path, Data: json.RawMessage(data)})
	}
	if res, err := ok("tail/abc", `{"query":"service: api"}`); err != nil || res.Status != backend.SubscribeStreamStatusOK {
		t.Errorf("subscribe = %+v, %v", res, err)
	}
	if res, _ := ok("other/abc", `{}`); res.Status != backend.SubscribeStreamStatusNotFound {
		t.Errorf("unknown path = %+v", res)
	}
	if _, err := ok("tail/abc", `{"query":"* | select count(*)"}`); err == nil {
		t.Error("SQL was accepted")
	}
	ds.cfg.LiveTail = false
	if res, err := ok("tail/abc", `{"query":"*"}`); err == nil || res.Status != backend.SubscribeStreamStatusPermissionDenied {
		t.Errorf("disabled = %+v, %v", res, err)
	}
}

func TestRunStream(t *testing.T) {
	old := tailInterval
	t.Cleanup(func() { tailInterval = old })
	tailInterval = 10 * time.Millisecond

	client := &fakeTail{shards: map[int][]*sls.LogGroupList{
		0: {logGroup(map[string]string{"_container_name_": "api"}, map[string]string{"level": "INFO", "msg": "a"})},
		1: {
			logGroup(map[string]string{"_container_name_": "web"}, map[string]string{"level": "ERROR", "msg": "b", "detail": "x"}),
			logGroup(map[string]string{"_container_name_": "web"}, map[string]string{"level": "INFO", "msg": "c"}),
		},
	}}
	ds := tailDatasource(client, true)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	sent := &packets{}
	err := ds.RunStream(ctx, &backend.RunStreamRequest{Path: "tail/x", Data: json.RawMessage(`{"query":"service: api or service: web"}`)}, backend.NewStreamSender(sent))
	if err != nil {
		t.Fatal(err)
	}
	client.mu.Lock()
	q := client.queries[0]
	client.mu.Unlock()
	if !strings.Contains(q, `regexp_like("__tag__:_container_name_"`) {
		t.Errorf("SPL = %s, want the renamed field under its SLS name", q)
	}
	pk := sent.decoded(t)
	if len(pk) != 2 {
		t.Fatalf("packets = %d, want one per tick with new logs", len(pk))
	}
	if pk[0].Schema == nil || pk[0].rows() != 2 || pk[1].rows() != 1 {
		t.Fatalf("first packet must carry the schema; rows = %d, %d", pk[0].rows(), pk[1].rows())
	}
	// The second batch has no detail but no new column either: data only, every column of the stream.
	if pk[1].Schema != nil || len(pk[1].Data.Values) != len(pk[0].Schema.Fields) {
		t.Errorf("second packet: schema %v, %d columns; want data only with all %d columns", pk[1].Schema != nil, len(pk[1].Data.Values), len(pk[0].Schema.Fields))
	}
	msgIdx := -1
	for i, f := range pk[0].Schema.Fields {
		if f.Name == "message" {
			msgIdx = i
		}
	}
	if msgIdx < 0 {
		t.Fatal("no message column")
	}
	lines := []string{pk[0].Data.Values[msgIdx][0].(string), pk[0].Data.Values[msgIdx][1].(string), pk[1].Data.Values[msgIdx][0].(string)}
	if !strings.HasPrefix(lines[0], `service="api" msg="a"`) && !strings.HasPrefix(lines[0], `service="web" msg="b"`) || !strings.HasPrefix(lines[2], `service="web" msg="c"`) {
		t.Errorf("lines = %q", lines)
	}
}

func TestRunStreamStopsOnPermissionError(t *testing.T) {
	client := &fakeTail{shards: map[int][]*sls.LogGroupList{0: nil}, pullErr: &sls.Error{HTTPCode: 403, Code: "Unauthorized", Message: "denied"}}
	ds := tailDatasource(client, true)
	sent := &packets{}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := ds.RunStream(ctx, &backend.RunStreamRequest{Path: "tail/x", Data: json.RawMessage(`{"query":"*"}`)}, backend.NewStreamSender(sent))
	if err == nil {
		t.Fatal("RunStream kept running after a permission error")
	}
	pk := sent.decoded(t)
	if len(pk) != 1 || pk[0].Schema == nil || pk[0].Schema.Meta == nil || len(pk[0].Schema.Meta.Notices) != 1 ||
		!strings.Contains(pk[0].Schema.Meta.Notices[0].Text, "log:GetCursorOrData") {
		t.Errorf("packets = %+v, want one notice naming the permissions", pk)
	}
}

// Live frames describe how ➕ / ➖ filter each field, as query frames do, so that a field only seen
// in live results (flattened JSON here) gets a where clause instead of a search on a missing field.
func TestTailFramesDescribeFilters(t *testing.T) {
	ds := tailDatasource(&fakeTail{}, true)
	tl := &tailer{ds: ds, logstore: "ls", cursors: map[int]*tailShard{}}
	rows, keys := tailRows(logGroup(map[string]string{"_container_name_": "api"},
		map[string]string{"level": "INFO", "msg": "a", "detail": `{"code":"E1"}`}))
	f, include := tl.frame(rows, keys)
	if include != data.IncludeAll {
		t.Fatalf("include = %v, want the schema with the first frame", include)
	}
	custom, _ := f.Meta.Custom.(map[string]any)
	fields, _ := custom[filterFieldsKey].(map[string]*filterDescriptor)
	if len(custom) != 2 || fields == nil || custom[logstoreKey] != "ls" {
		t.Fatalf("custom meta = %v, want only the filter descriptors and the logstore", custom)
	}
	if d := fields["detail_code"]; d == nil || d.Search || !strings.Contains(d.Expr, `json_extract_scalar("detail", '$["code"]')`) {
		t.Errorf("detail_code = %+v", d)
	}
	if d := fields["service"]; d == nil || d.Key != "service" || !d.Search {
		t.Errorf("service = %+v", d)
	}
	if _, include := tl.frame(rows, keys); include != data.IncludeDataOnly {
		t.Errorf("include = %v, want data only without new columns", include)
	}
}

func ptr[T any](v T) *T { return &v }
