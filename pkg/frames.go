package main

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/grafana/grafana-plugin-sdk-go/data"
)

// ---------- logs ----------

// buildLogsFrame turns search and SPL results into a frame for the Logs panel: the row timestamp,
// a readable line, an id, and every field as its own column (so field overrides such as data
// links keep working). The field rules run first, column by column.
//
// keys gives each row's fields in SLS order (nil when unknown: sorted), which the line follows.
//
// Grafana takes the severity from a field named "level"; when the configured level field has
// another name it is copied to "detected_level".
//
// The returned ruleFields tell how filters reach the fields the rules produced; describeFilters
// turns them into the frame's filter descriptors.
func buildLogsFrame(logs []map[string]string, keys [][]string, f *logsView) (*data.Frame, ruleFields) {
	n := len(logs)
	t, run := f.table(logs)

	names := make([]string, 0, len(t.cols))
	for k := range t.cols {
		names = append(names, k)
	}
	// Map iteration order is random; sort so columns keep the same order across refreshes.
	sort.Strings(names)

	// The line: the configured line fields first, then (rest) the log's own fields in the order
	// they were written. Meta fields (__*) and fields produced by rules join only when listed; the
	// level field is shown by Grafana as the level, so it is left out unless listed. Excluded
	// fields never join (they stay in the log details).
	listed := make(map[string]bool, len(f.lineFields))
	var fixed []lineColumn
	for _, k := range f.lineFields {
		if c := t.cols[k]; c != nil && !listed[k] {
			listed[k] = true
			fixed = append(fixed, lineColumn{name: k, col: c})
		}
	}
	// rest resolves an SLS key to the column shown for it, once per key; nil when it stays out.
	// Keys showing the same column (a rename onto an own field) share one entry.
	rest := map[string]*lineColumn{}
	byName := map[string]*lineColumn{}
	resolve := func(key string) *lineColumn {
		lc, ok := rest[key]
		if ok {
			return lc
		}
		name := key
		if shown, renamed := f.shownNames[key]; renamed {
			name = shown
		}
		if c := t.cols[name]; c != nil && !strings.HasPrefix(key, "__") && !listed[name] && name != f.levelField && !f.lineExclude[name] {
			if lc = byName[name]; lc == nil {
				lc = &lineColumn{name: name, col: c, row: -1}
				byName[name] = lc
			}
		}
		rest[key] = lc
		return lc
	}

	stamps := rowTimestamps(logs, t, run.times, f.timeField)
	lines := make([]string, n)
	ids := make([]string, n)
	pack, meta := t.cols["__tag__:__pack_id__"], t.cols["__pack_meta__"]
	// One scratch buffer for all rows: each line costs exactly one allocation (the string).
	buf := make([]byte, 0, 512)
	var lastKeys []string
	var lastCols []*lineColumn
	for i := 0; i < n; i++ {
		buf = buf[:0]
		for _, lc := range fixed {
			buf = lc.append(buf, i)
		}
		if f.lineRest {
			var rowKeys []string
			if keys != nil && keys[i] != nil {
				rowKeys = keys[i]
			} else {
				rowKeys = sortedKeys(logs[i])
			}
			// Rows sharing a key slice (see decodeObject) resolve it once.
			if len(rowKeys) == 0 || len(lastKeys) != len(rowKeys) || &lastKeys[0] != &rowKeys[0] {
				lastKeys, lastCols = rowKeys, lastCols[:0]
				for _, k := range rowKeys {
					if lc := resolve(k); lc != nil {
						lastCols = append(lastCols, lc)
					}
				}
			}
			for _, lc := range lastCols {
				if lc.row != i {
					lc.row = i
					buf = lc.append(buf, i)
				}
			}
		}
		lines[i] = string(buf)
		if pack != nil && meta != nil && pack.present[i] && meta.present[i] {
			ids[i] = pack.values[i] + "/" + meta.values[i]
		} else {
			ids[i] = hashID(stamps[i], lines[i], i)
		}
	}

	frame := data.NewFrame("logs",
		data.NewField("time", nil, stamps),
		data.NewField("message", nil, lines),
		data.NewField("id", nil, ids),
	)
	for _, k := range names {
		if k == "id" || k == "time" || k == "message" || k == "detected_level" {
			continue // the log's own field would collide with a field of the frame; it is part of the line
		}
		frame.Fields = append(frame.Fields, data.NewField(k, nil, t.cols[k].values))
	}
	if f.levelField != "level" {
		if c := t.cols[f.levelField]; c != nil {
			frame.Fields = append(frame.Fields, data.NewField("detected_level", nil, c.values))
		}
	}
	// How field filters (➕ / ➖, dashboard filters) reach fields the rules produced: flattened JSON
	// fields through an SPL expression, other produced fields not at all (they exist only in
	// Grafana). Fields of the logs and renamed ones are filtered by name.
	produced := ruleFields{}
	for _, k := range names {
		if e := f.fieldExpr(k, run); e != "" {
			produced[k] = e
		} else if f.derived[k] {
			produced[k] = ""
		}
	}
	frame.Meta = &data.FrameMeta{PreferredVisualization: data.VisTypeLogs}
	if run.flattenLimited {
		frame.Meta.Notices = append(frame.Meta.Notices, data.Notice{Severity: data.NoticeSeverityInfo, Text: fmt.Sprintf(
			"Only %d nested fields were flattened; the JSON of the others stays in the line. Raise \"Max flattened fields\" in the data source settings to flatten more.", f.maxFlattened)})
	}
	return frame, produced
}

// ruleFields maps the fields the rules produced in a result to the SPL expression reading them
// (flattened JSON), or to "" when SLS cannot filter on them (they exist only in Grafana).
type ruleFields map[string]string

type lineColumn struct {
	name string
	col  *column
	row  int // last row this column was written to
}

// append writes ` name="value"` (without the leading space on the first pair) when the row has a
// value.
func (lc *lineColumn) append(buf []byte, i int) []byte {
	if !lc.col.present[i] {
		return buf
	}
	if len(buf) > 0 {
		buf = append(buf, ' ')
	}
	buf = append(buf, lc.name...)
	buf = append(buf, '=')
	return appendValue(buf, lc.col.values[i])
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// rowTimestamps returns the timestamp of each row: from the time rule that wrote the time field,
// else from a time field the row has, else (no rule configured it) SLS's __time__ in seconds.
func rowTimestamps(logs []map[string]string, t *table, times rowTimes, timeField string) []time.Time {
	out := make([]time.Time, t.n)
	col := t.cols[timeField]
	for i := range out {
		switch {
		case times.set != nil && times.set[i]:
			out[i] = times.t[i]
			continue
		case col != nil && col.present[i]:
			if ts, err := parseTimeValue(col.values[i], time.UTC); err == nil {
				out[i] = ts
				continue
			}
		}
		if sec, err := strconv.ParseInt(logs[i]["__time__"], 10, 64); err == nil {
			out[i] = time.Unix(sec, 0)
		}
	}
	return out
}

// appendValue writes a line value: JSON objects and arrays (nested fields, which collectors store
// as JSON text) as they are, so they stay readable and valid JSON; other values quoted, with " and
// \ escaped as in logfmt.
func appendValue(buf []byte, v string) []byte {
	if n := len(v); n >= 2 && (v[0] == '{' && v[n-1] == '}' || v[0] == '[' && v[n-1] == ']') && json.Valid([]byte(v)) {
		return append(buf, v...)
	}
	buf = append(buf, '"')
	if strings.IndexByte(v, '"') < 0 && strings.IndexByte(v, '\\') < 0 {
		buf = append(buf, v...)
	} else {
		for i := 0; i < len(v); i++ {
			if v[i] == '"' || v[i] == '\\' {
				buf = append(buf, '\\')
			}
			buf = append(buf, v[i])
		}
	}
	return append(buf, '"')
}

// hashID identifies a row without pack data (deduplication, permalinks): a hash of time and line
// suffixed with the row index, so identical logs are not merged.
func hashID(t time.Time, line string, row int) string {
	h := fnv.New64a()
	var buf [8]byte
	ns := t.UnixNano()
	for i := range buf {
		buf[i] = byte(ns >> (8 * i))
	}
	_, _ = h.Write(buf[:])
	_, _ = h.Write([]byte(line))
	return strconv.FormatUint(h.Sum64(), 36) + "_" + strconv.Itoa(row)
}

// ---------- SQL ----------

type columnKind int

const (
	kindString columnKind = iota
	kindNumber
	kindBool
	kindTime
)

// buildSQLFrame turns SQL results into a typed frame. keys gives the column order and columnTypes
// (from the GetLogs meta) the SLS types; types that are absent or unknown are inferred from values.
//
// When the result has a time column it becomes a time series: rows are sorted by time and, if there
// are string columns, converted from long to wide so that every distinct combination of string
// values becomes its own series (what plugin 2.x expressed with ycol "group#:#value").
func buildSQLFrame(keys, columnTypes []string, rows []map[string]string, timeColumn string, loc *time.Location, maxWideCells int) (*data.Frame, error) {
	if len(keys) == 0 && len(rows) > 0 {
		for k := range rows[0] {
			keys = append(keys, k)
		}
		sort.Strings(keys)
	}

	// Rows whose time cannot be read have no place in time series: they are left out, with a notice,
	// instead of failing the whole query.
	hasTime := timeColumn != "" && slices.Contains(keys, timeColumn)
	times := make([]time.Time, 0, len(rows))
	dropped := 0
	if hasTime {
		kept := make([]map[string]string, 0, len(rows))
		for _, row := range rows {
			t, err := parseTimeValue(row[timeColumn], loc)
			if err != nil {
				dropped++
				continue
			}
			kept = append(kept, row)
			times = append(times, t)
		}
		// Ascending time, as long-to-wide and the time series panel need; stable, so rows of one
		// time keep SLS's order.
		order := timeOrder(times)
		rows, times = permute(kept, order), permute(times, order)
	}

	frame := data.NewFrame("")
	timeIdx := -1
	for i, k := range keys {
		if hasTime && k == timeColumn {
			frame.Fields = append(frame.Fields, data.NewField(k, nil, times))
			timeIdx = len(frame.Fields) - 1
			continue
		}
		values := make([]string, len(rows))
		for r, row := range rows {
			values[r] = row[k]
		}
		typeName := ""
		if i < len(columnTypes) {
			typeName = columnTypes[i]
		}
		kind := inferKind(typeName, values)
		if kind == kindNumber && hasUnsafeInteger(values) {
			kind = kindString // ids and nanosecond values that float64 cannot hold keep their digits
		}
		frame.Fields = append(frame.Fields, typedField(k, kind, values, loc))
	}

	if timeIdx < 0 {
		return frame, nil
	}
	out, err := toTimeSeries(frame, timeIdx, maxWideCells)
	if err == nil && dropped > 0 {
		out.Meta.Notices = append(out.Meta.Notices, data.Notice{Severity: data.NoticeSeverityWarning,
			Text: fmt.Sprintf("%d rows were left out: their %q value is empty or not a time", dropped, timeColumn)})
	}
	return out, err
}

// maxSafeInteger is the largest integer float64 holds exactly (2^53).
const maxSafeInteger = 1 << 53

// hasUnsafeInteger reports whether an integer value of the column is beyond ±2^53, where a number
// field would show a different value.
func hasUnsafeInteger(values []string) bool {
	for _, v := range values {
		if strings.ContainsAny(v, ".eE") {
			continue
		}
		i, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			if _, uerr := strconv.ParseUint(v, 10, 64); uerr == nil {
				return true
			}
			if len(strings.TrimLeft(v, "-+0123456789")) == 0 && len(v) > 16 {
				return true // beyond int64
			}
			continue
		}
		if i > maxSafeInteger || i < -maxSafeInteger {
			return true
		}
	}
	return false
}

// toTimeSeries turns a frame sorted by time into time series.
func toTimeSeries(frame *data.Frame, timeIdx int, maxWideCells int) (*data.Frame, error) {
	// Time first, as long-to-wide and the time series panel require.
	fields := make([]*data.Field, 0, len(frame.Fields))
	fields = append(fields, frame.Fields[timeIdx])
	for i, f := range frame.Fields {
		if i != timeIdx {
			fields = append(fields, f)
		}
	}
	frame.Fields = fields

	hasString := false
	for _, f := range frame.Fields[1:] {
		switch f.Type() {
		case data.FieldTypeNullableString:
			hasString = true
		case data.FieldTypeNullableBool:
			// long-to-wide treats bool as a dimension too; keep it as a label value.
			hasString = true
		}
	}
	if !hasString {
		frame.Meta = &data.FrameMeta{Type: data.FrameTypeTimeSeriesWide}
		return frame, nil
	}
	if cells := wideCells(frame); maxWideCells > 0 && cells > maxWideCells {
		return nil, userError("the result would become %d time series cells (limit %d): reduce the string columns or their distinct values, "+
			"aggregate further, or raise \"Max wide-table cells\" in the data source settings", cells, maxWideCells)
	}
	if n, _ := frame.RowLen(); n == 0 {
		frame.Meta = &data.FrameMeta{Type: data.FrameTypeTimeSeriesWide} // no data: no series, not an error
		return frame, nil
	}
	wide, err := data.LongToWide(frame, nil)
	if err != nil {
		return nil, userError("cannot turn the result into time series (one row per time and string-column combination is required): %v", err)
	}
	wide.Meta = &data.FrameMeta{Type: data.FrameTypeTimeSeriesWide}
	return wide, nil
}

// wideCells estimates the cells LongToWide creates: distinct times × distinct combinations of the
// dimension (string, bool) columns × value columns. It caps at math.MaxInt.
func wideCells(frame *data.Frame) int {
	n, _ := frame.RowLen()
	times := make(map[time.Time]struct{}, n)
	combos := make(map[string]struct{})
	values := 0
	var dims []*data.Field
	for _, f := range frame.Fields[1:] {
		switch f.Type() {
		case data.FieldTypeNullableString, data.FieldTypeNullableBool:
			dims = append(dims, f)
		default:
			values++
		}
	}
	var key strings.Builder
	for i := 0; i < n; i++ {
		if t, ok := frame.Fields[0].ConcreteAt(i); ok {
			times[t.(time.Time)] = struct{}{}
		}
		key.Reset()
		for _, d := range dims {
			if v, ok := d.ConcreteAt(i); ok {
				fmt.Fprint(&key, v, "\x00")
			} else {
				key.WriteString("\x01\x00")
			}
		}
		combos[key.String()] = struct{}{}
	}
	cells := len(times)
	for _, m := range []int{len(combos), max(values, 1)} {
		if cells > 0 && m > math.MaxInt/cells {
			return math.MaxInt
		}
		cells *= m
	}
	return cells
}

// timeOrder returns the indexes of times in ascending order; equal times keep their order.
func timeOrder(times []time.Time) []int {
	idx := make([]int, len(times))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return times[idx[a]].Before(times[idx[b]]) })
	return idx
}

// permute returns s reordered by order.
func permute[T any](s []T, order []int) []T {
	out := make([]T, len(order))
	for i, j := range order {
		out[i] = s[j]
	}
	return out
}

// inferKind maps an SLS SQL column type to a field kind; when the type is missing or unknown it
// looks at the values: all non-null values numeric → number, all true/false → bool.
func inferKind(typeName string, values []string) columnKind {
	t := strings.ToLower(typeName)
	switch {
	case strings.Contains(t, "int"), strings.Contains(t, "double"), strings.Contains(t, "float"),
		strings.Contains(t, "real"), strings.Contains(t, "decimal"), t == "long":
		return kindNumber
	case t == "boolean" || t == "bool":
		return kindBool
	case strings.Contains(t, "timestamp"):
		return kindTime
	case t != "" && t != "unknown":
		return kindString
	}

	allNum, allBool, nonNull := true, true, false
	for _, v := range values {
		if isNull(v) {
			continue
		}
		nonNull = true
		if _, err := strconv.ParseFloat(v, 64); err != nil {
			allNum = false
		}
		if v != "true" && v != "false" {
			allBool = false
		}
	}
	switch {
	case nonNull && allNum:
		return kindNumber
	case nonNull && allBool:
		return kindBool
	}
	return kindString
}

func isNull(v string) bool { return v == "" || v == "null" }

func typedField(name string, kind columnKind, values []string, loc *time.Location) *data.Field {
	switch kind {
	case kindNumber:
		out := make([]*float64, len(values))
		for i, v := range values {
			if f, err := strconv.ParseFloat(v, 64); err == nil && !isNull(v) && !math.IsNaN(f) {
				out[i] = &f
			}
		}
		return data.NewField(name, nil, out)
	case kindBool:
		out := make([]*bool, len(values))
		for i, v := range values {
			if !isNull(v) {
				b := v == "true"
				out[i] = &b
			}
		}
		return data.NewField(name, nil, out)
	case kindTime:
		out := make([]*time.Time, len(values))
		for i, v := range values {
			if t, err := parseTimeValue(v, loc); err == nil {
				out[i] = &t
			}
		}
		return data.NewField(name, nil, out)
	default:
		out := make([]*string, len(values))
		for i, v := range values {
			if !isNull(v) {
				s := v
				out[i] = &s
			}
		}
		return data.NewField(name, nil, out)
	}
}

var timeLayouts = []string{
	time.RFC3339Nano,
	"2006-01-02T15:04:05.999999999",
	"2006-01-02 15:04:05.999999999Z07:00",
	"2006-01-02 15:04:05.999999999 Z07:00",
	"2006-01-02 15:04:05.999999999",
	"2006-01-02 15:04",
	"2006/01/02 15:04:05.999999999",
	"2006/01/02 15:04",
	"2006-01-02",
	"2006/01/02",
}

// parseTimeValue accepts unix seconds, milliseconds or nanoseconds (decided by magnitude) and common
// date-time strings. Strings without an offset are read in loc, the SLS SQL time zone (UTC+8 by
// default). Numeric time such as __time__ or $__timeGroup(__time__) has no such ambiguity.
func parseTimeValue(v string, loc *time.Location) (time.Time, error) {
	// Integers first: fast, and exact for 19-digit nanosecond values that float64 cannot hold.
	if i, err := strconv.ParseInt(v, 10, 64); err == nil {
		switch abs := max(i, -i); {
		case abs < 1e11:
			return time.Unix(i, 0), nil
		case abs < 1e14:
			return time.UnixMilli(i), nil
		case abs < 1e17:
			return time.UnixMicro(i), nil
		default:
			return time.Unix(0, i), nil
		}
	}
	if f, err := strconv.ParseFloat(v, 64); err == nil {
		switch abs := math.Abs(f); {
		case abs < 1e11:
			sec, frac := math.Modf(f)
			return time.Unix(int64(sec), int64(frac*1e9)), nil
		case abs < 1e14:
			return time.UnixMilli(int64(f)), nil
		case abs < 1e17:
			return time.UnixMicro(int64(f)), nil
		default:
			return time.Unix(0, int64(f)), nil
		}
	}
	for _, layout := range timeLayouts {
		if t, err := time.ParseInLocation(layout, v, loc); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("cannot parse %q as time", v)
}

// ---------- logs volume ----------

// buildVolumeFrames turns `time, level, count` SQL rows into one series per level, the shape the
// logs volume histogram expects: a time field and a number field labelled with the level.
func buildVolumeFrames(rows []map[string]string, loc *time.Location) (data.Frames, error) {
	type series struct {
		times  []time.Time
		counts []float64
	}
	byLevel := map[string]*series{}
	for _, r := range rows {
		t, err := parseTimeValue(r["time"], loc)
		if err != nil {
			return nil, err
		}
		c, _ := strconv.ParseFloat(r["count"], 64)
		level := strings.ToLower(r["level"])
		if isNull(level) {
			level = "unknown"
		}
		s := byLevel[level]
		if s == nil {
			s = &series{}
			byLevel[level] = s
		}
		s.times = append(s.times, t)
		s.counts = append(s.counts, c)
	}
	levels := make([]string, 0, len(byLevel))
	for l := range byLevel {
		levels = append(levels, l)
	}
	sort.Strings(levels)
	frames := make(data.Frames, 0, len(levels))
	for _, l := range levels {
		s := byLevel[l]
		order := timeOrder(s.times)
		f := data.NewFrame("",
			data.NewField("time", nil, permute(s.times, order)),
			data.NewField("count", data.Labels{"level": l}, permute(s.counts, order)),
		)
		f.Meta = &data.FrameMeta{Type: data.FrameTypeTimeSeriesMulti}
		frames = append(frames, f)
	}
	return frames, nil
}
