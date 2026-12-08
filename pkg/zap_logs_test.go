package main

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/grafana/grafana-plugin-sdk-go/backend"
)

// zapLog is a zap JSON log as Logtail collects it: the whole JSON object in one field.
var zapLog = map[string]string{
	"__time__": "1700000000", "__tag__:__hostname__": "web-1",
	"content": `{"level":"warn","time":"2023-11-14T22:13:20.037Z","caller":"svc/api.go:7","msg":"rejected"}`,
}

// firstValue is the first value of a field of a logs frame; nil when there is no such field.
func firstValue(t *testing.T, logs []map[string]string, cfg logsConfig, field string) any {
	t.Helper()
	view := compileLogsView(cfg)
	if len(view.problems) > 0 {
		t.Fatal(view.problems)
	}
	for _, fd := range buildLogsFrame(logs, nil, &view).Fields {
		if fd.Name != field || fd.Len() == 0 {
			continue
		}
		switch v := fd.CopyAt(0).(type) {
		case *string:
			return *v
		case *time.Time:
			return *v
		default:
			return v
		}
	}
	return nil
}

func TestZapJSONRecommendedConfig(t *testing.T) {
	// The configuration the README recommends for logs written as one JSON object.
	rules := append(append([]fieldRule{}, defaultFieldRules...), fieldRule{Type: "time", From: "content_time", To: "timestamp"})
	cfg := logsConfig{Rules: &rules, LevelField: "content_level"}
	if got := firstValue(t, []map[string]string{zapLog}, cfg, "detected_level"); got != "warn" {
		t.Errorf("detected_level = %v", got)
	}
	// The row time is the log's own millisecond time, not __time__'s whole second.
	got, _ := firstValue(t, []map[string]string{zapLog}, cfg, "time").(time.Time)
	if want := time.Date(2023, 11, 14, 22, 13, 20, 37e6, time.UTC); !got.Equal(want) {
		t.Errorf("row time %v, want %v", got, want)
	}
}

func TestIncompleteRetrySeconds(t *testing.T) {
	load := func(seconds int) (*settings, error) {
		jsonData, _ := json.Marshal(map[string]any{"project": "p", "limits": map[string]int{"incompleteRetrySeconds": seconds}})
		return loadSettings(backend.DataSourceInstanceSettings{URL: "cn-hangzhou.log.aliyuncs.com", JSONData: jsonData,
			DecryptedSecureJSONData: map[string]string{"accessKeyId": "a", "accessKeySecret": "b"}})
	}
	cfg, err := load(20)
	if err != nil {
		t.Fatal(err)
	}
	ds := &datasource{cfg: cfg}
	if ds.retryBudget(false) != 20*time.Second || ds.retryBudget(true) != completeRetryAlert {
		t.Errorf("budgets %v %v", ds.retryBudget(false), ds.retryBudget(true))
	}
	if cfg, _ = load(0); (&datasource{cfg: cfg}).retryBudget(false) != completeRetryDashboard {
		t.Error("0 means the default")
	}
	if _, err := load(maxIncompleteRetrySeconds + 1); err == nil {
		t.Errorf("more than %d seconds must be refused", maxIncompleteRetrySeconds)
	}
}
