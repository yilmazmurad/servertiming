package servertiming

import (
	"bytes"
	"errors"
	"log/slog"
	"math"
	"strings"
	"testing"
	"time"
)

func TestFormatMetric(t *testing.T) {
	tests := []struct {
		name string
		m    Metric
		want string
	}{
		{"dur and desc", NewMetric("db", 53200*time.Microsecond, "Main query"), `db;dur=53.2;desc="Main query"`},
		{"dur only", NewMetric("app", 123*time.Millisecond), "app;dur=123"},
		{"zero dur", NewMetric("z", 0), "z;dur=0"},
		{"explicit zero vs mark", Mark("cache", "HIT"), "cache;desc=HIT"},
		{"mark no desc", Mark("miss"), "miss"},
		{"negative clamped", NewMetric("n", -5*time.Second), "n;dur=0"},
		{"nanoseconds", NewMetric("ns", 1*time.Nanosecond), "ns;dur=0.000001"},
		{"micro", NewMetric("us", 1500*time.Nanosecond), "us;dur=0.0015"},
		{"trailing zeros", NewMetric("t", 1500*time.Microsecond), "t;dur=1.5"},
		{"sub ms", NewMetric("s", 250*time.Microsecond), "s;dur=0.25"},
		{"large", NewMetric("big", time.Duration(math.MaxInt64)), "big;dur=9223372036854.775807"},
		{"desc token chars", NewMetric("a", 0, "a-b_c.d"), "a;dur=0;desc=a-b_c.d"},
		{"desc quoted", Mark("c", `say "hi" \ bye`), `c;desc="say \"hi\" \\ bye"`},
		{"desc ctl stripped", Mark("c", "a\r\nb"), "c;desc=ab"},
		{"desc only ctl", Mark("c", "\n"), "c"},
		{"desc comma", Mark("c", "a,b"), `c;desc="a,b"`},
		{"desc semicolon", Mark("c", "a;b"), `c;desc="a;b"`},
		{"desc utf8", Mark("c", "açıklama"), `c;desc="açıklama"`},
		{"invalid name", NewMetric("bad name", time.Second), ""},
		{"empty name", NewMetric("", time.Second), ""},
		{"name with separator", Mark("a;b"), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.m.String(); got != tt.want {
				t.Errorf("String() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestFormat(t *testing.T) {
	got := Format([]Metric{
		NewMetric("db", 53*time.Millisecond),
		Mark("bad name"),
		Mark("cache", "HIT"),
		NewMetric("app", 47500*time.Microsecond),
	})
	want := "db;dur=53, cache;desc=HIT, app;dur=47.5"
	if got != want {
		t.Errorf("Format = %q, want %q", got, want)
	}
	if Format(nil) != "" {
		t.Error("Format(nil) should be empty")
	}
	if Format([]Metric{Mark("")}) != "" {
		t.Error("all invalid should be empty")
	}
}

func TestValidNameAndValidate(t *testing.T) {
	valid := []string{"a", "db", "total.time", "a-b_c", "!#$%&'*+-.^_`|~", "X9"}
	for _, n := range valid {
		if !ValidName(n) {
			t.Errorf("ValidName(%q) = false", n)
		}
		if err := (Metric{Name: n}).Validate(); err != nil {
			t.Errorf("Validate(%q) = %v", n, err)
		}
	}
	invalid := []string{"", "a b", "a,b", "a;b", "a=b", "\"a\"", "a/b", "\n", "é", "(a)"}
	for _, n := range invalid {
		if ValidName(n) {
			t.Errorf("ValidName(%q) = true", n)
		}
		err := (Metric{Name: n}).Validate()
		if !errors.Is(err, ErrInvalidName) {
			t.Errorf("Validate(%q) = %v, want ErrInvalidName", n, err)
		}
		var ine *InvalidNameError
		if !errors.As(err, &ine) || ine.Name != n {
			t.Errorf("Validate(%q): not InvalidNameError", n)
		}
		if !strings.Contains(err.Error(), "invalid metric name") {
			t.Errorf("error text %q", err.Error())
		}
	}
}

func TestMetricLogValue(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	logger.Info("m", "metric", NewMetric("db", 1500*time.Microsecond, "q"), "neg", NewMetric("n", -time.Second), "mark", Mark("cache"))
	out := buf.String()
	for _, want := range []string{`"metric":{"name":"db","dur_ms":1.5,"desc":"q"}`, `"neg":{"name":"n","dur_ms":0}`, `"mark":{"name":"cache"}`} {
		if !strings.Contains(out, want) {
			t.Errorf("log %s missing %s", out, want)
		}
	}
}

func TestRecorderLogValue(t *testing.T) {
	r := NewRecorder()
	r.Record("db", 2*time.Millisecond)
	r.Mark("cache", "HIT")
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("r", "timing", r)
	out := buf.String()
	for _, want := range []string{`"count":2`, `"header":"db;dur=2, cache;desc=HIT"`, `"cache":{"name":"cache","desc":"HIT"}`} {
		if !strings.Contains(out, want) {
			t.Errorf("log %s missing %s", out, want)
		}
	}
	var nilRec *Recorder
	_ = nilRec.LogValue()
}
