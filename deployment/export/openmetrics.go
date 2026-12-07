// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package export

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/klauspost/compress/zstd"
)

// sample is a single time-series value.
type sample struct {
	ts    time.Time
	value float64
}

type series struct {
	name    string
	labels  map[string]string
	key     string
	samples []sample
}

// metricSet accumulates time series and renders them as OpenMetrics text that
// `promtool tsdb create-blocks-from openmetrics` accepts: gauges only, each
// metric family contiguous, series sorted, samples sorted by time without
// duplicates, and a trailing "# EOF".
type metricSet struct {
	mut    sync.Mutex
	series map[string]*series
}

func newMetricSet() *metricSet {
	return &metricSet{series: map[string]*series{}}
}

var (
	invalidMetricCharsRe = regexp.MustCompile(`[^a-zA-Z0-9_:]+`)
	invalidLabelCharsRe  = regexp.MustCompile(`[^a-zA-Z0-9_]+`)
	multiUnderscoreRe    = regexp.MustCompile(`_+`)
)

// toSnake converts "CPUUtilization" or "os.cpuUtilization.user" to
// "cpu_utilization" / "os_cpu_utilization_user".
func toSnake(s string) string {
	var b strings.Builder
	runes := []rune(s)
	for i, r := range runes {
		if unicode.IsUpper(r) {
			prevLower := i > 0 && (unicode.IsLower(runes[i-1]) || unicode.IsDigit(runes[i-1]))
			nextLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
			prevUpper := i > 0 && unicode.IsUpper(runes[i-1])
			if i > 0 && (prevLower || (prevUpper && nextLower)) {
				b.WriteByte('_')
			}
			b.WriteRune(unicode.ToLower(r))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// metricName builds a valid Prometheus metric name from parts.
func metricName(parts ...string) string {
	var cleaned []string
	for _, p := range parts {
		p = invalidMetricCharsRe.ReplaceAllString(toSnake(p), "_")
		p = strings.Trim(multiUnderscoreRe.ReplaceAllString(p, "_"), "_")
		if p != "" {
			cleaned = append(cleaned, strings.ToLower(p))
		}
	}
	name := strings.Join(cleaned, "_")
	if name == "" || unicode.IsDigit(rune(name[0])) {
		name = "m_" + name
	}
	return name
}

// labelName builds a valid Prometheus label name.
func labelName(s string) string {
	s = invalidLabelCharsRe.ReplaceAllString(toSnake(s), "_")
	s = strings.Trim(multiUnderscoreRe.ReplaceAllString(s, "_"), "_")
	if s == "" || unicode.IsDigit(rune(s[0])) {
		s = "l_" + s
	}
	if strings.HasPrefix(s, "__") {
		s = "l" + s
	}
	return strings.ToLower(s)
}

func seriesKey(name string, labels map[string]string) string {
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(name)
	b.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(k)
		b.WriteString(`="`)
		b.WriteString(escapeLabelValue(labels[k]))
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String()
}

func escapeLabelValue(v string) string {
	v = strings.ReplaceAll(v, `\`, `\\`)
	v = strings.ReplaceAll(v, "\n", `\n`)
	return strings.ReplaceAll(v, `"`, `\"`)
}

// add appends a sample. NaN and infinite values are skipped.
func (m *metricSet) add(name string, labels map[string]string, ts time.Time, value float64) {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return
	}
	clean := make(map[string]string, len(labels))
	for k, v := range labels {
		if v == "" {
			continue
		}
		clean[labelName(k)] = v
	}
	key := seriesKey(name, clean)

	m.mut.Lock()
	defer m.mut.Unlock()
	s, ok := m.series[key]
	if !ok {
		s = &series{name: name, labels: clean, key: key}
		m.series[key] = s
	}
	s.samples = append(s.samples, sample{ts: ts, value: value})
}

// empty reports whether no samples were added.
func (m *metricSet) empty() bool {
	m.mut.Lock()
	defer m.mut.Unlock()
	return len(m.series) == 0
}

// writeTo renders the set as OpenMetrics text.
func (m *metricSet) writeTo(w io.Writer) error {
	m.mut.Lock()
	defer m.mut.Unlock()

	all := make([]*series, 0, len(m.series))
	for _, s := range m.series {
		all = append(all, s)
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].name != all[j].name {
			return all[i].name < all[j].name
		}
		return all[i].key < all[j].key
	})

	bw := bufio.NewWriterSize(w, 1<<20)
	lastFamily := ""
	for _, s := range all {
		if s.name != lastFamily {
			if _, err := fmt.Fprintf(bw, "# TYPE %s gauge\n", s.name); err != nil {
				return err
			}
			lastFamily = s.name
		}
		sort.SliceStable(s.samples, func(i, j int) bool { return s.samples[i].ts.Before(s.samples[j].ts) })
		var lastTS int64 = math.MinInt64
		for _, smp := range s.samples {
			ms := smp.ts.UnixMilli()
			if ms == lastTS {
				continue
			}
			lastTS = ms
			if _, err := fmt.Fprintf(bw, "%s %s %s\n", s.key, strconv.FormatFloat(smp.value, 'g', -1, 64), strconv.FormatFloat(float64(ms)/1000, 'f', 3, 64)); err != nil {
				return err
			}
		}
	}
	if _, err := bw.WriteString("# EOF\n"); err != nil {
		return err
	}
	return bw.Flush()
}

// putZstd streams the output of write, zstd-compressed, into out as name.
func putZstd(ctx context.Context, out Output, name string, write func(w io.Writer) error) error {
	pr, pw := io.Pipe()
	go func() {
		enc, err := zstd.NewWriter(pw, zstd.WithEncoderLevel(zstd.SpeedDefault))
		if err != nil {
			pw.CloseWithError(err)
			return
		}
		if err := write(enc); err != nil {
			enc.Close()
			pw.CloseWithError(err)
			return
		}
		pw.CloseWithError(enc.Close())
	}()
	_, err := out.Put(ctx, name, pr)
	pr.CloseWithError(io.ErrClosedPipe)
	return err
}

// putMetricSet writes a metric set as aws/openmetrics/<component>.txt.zst, the
// location from which the viewer backfills its Prometheus.
func putMetricSet(ctx context.Context, out Output, component string, set *metricSet) error {
	if set.empty() {
		return nil
	}
	return putZstd(ctx, out, "aws/openmetrics/"+component+".txt.zst", set.writeTo)
}
