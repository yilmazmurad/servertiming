package servertiming

import (
	"errors"
	"net/http"
	"reflect"
	"testing"
	"time"
)

func ms(f float64) time.Duration { return time.Duration(f * float64(time.Millisecond)) }

func TestParse(t *testing.T) {
	tests := []struct {
		in   string
		want []Metric
	}{
		{"", nil},
		{"   ", nil},
		{",,,", nil},
		{"miss", []Metric{Mark("miss")}},
		{"db;dur=53", []Metric{NewMetric("db", 53*time.Millisecond)}},
		{"db;dur=53.2;desc=\"Main query\"", []Metric{NewMetric("db", ms(53.2), "Main query")}},
		{"cache;desc=HIT", []Metric{Mark("cache", "HIT")}},
		{"db;dur=53, app;dur=47.2", []Metric{NewMetric("db", 53*time.Millisecond), NewMetric("app", ms(47.2))}},
		{"  db ; dur = 53 ; desc = \"a b\" ,  cache ; desc = HIT , ", []Metric{NewMetric("db", 53*time.Millisecond, "a b"), Mark("cache", "HIT")}},
		{"db;DUR=5;DESC=\"X\"", []Metric{NewMetric("db", 5*time.Millisecond, "X")}},
		{"db;foo=bar;dur=5;baz", []Metric{NewMetric("db", 5*time.Millisecond)}},
		{"db;dur=\"12.5\"", []Metric{NewMetric("db", ms(12.5))}},
		{"db;dur=abc", []Metric{Mark("db")}},
		{"db;dur=NaN", []Metric{Mark("db")}},
		{"db;dur=+Inf", []Metric{Mark("db")}},
		{"db;dur=-3", []Metric{NewMetric("db", 0)}},
		{"db;dur", []Metric{Mark("db")}},
		{"db;dur=1;dur=2;desc=a;desc=b", []Metric{NewMetric("db", time.Millisecond, "a")}},
		{"db;;dur=1;", []Metric{NewMetric("db", time.Millisecond)}},
		{"db;desc=\"say \\\"hi\\\" , ok\"", []Metric{Mark("db", `say "hi" , ok`)}},
		{"db;desc=\"back\\\\slash\"", []Metric{Mark("db", `back\slash`)}},
		{"db;desc=\"semi;colon,comma\", x", []Metric{Mark("db", "semi;colon,comma"), Mark("x")}},
		{"db;desc=", []Metric{Mark("db")}},
		{"db;desc=\"\"", []Metric{Mark("db")}},
		{"db;dur=0", []Metric{NewMetric("db", 0)}},
		{"db;dur=.5", []Metric{NewMetric("db", ms(0.5))}},
		{"a,b,c", []Metric{Mark("a"), Mark("b"), Mark("c")}},
		{"db;desc=\"tab\\there\"", []Metric{Mark("db", "tabthere")}},
	}
	for _, tt := range tests {
		got, err := Parse(tt.in)
		if err != nil {
			t.Errorf("Parse(%q) error: %v", tt.in, err)
			continue
		}
		if !reflect.DeepEqual(got, tt.want) {
			t.Errorf("Parse(%q) = %#v, want %#v", tt.in, got, tt.want)
		}
	}
}

func TestParseErrors(t *testing.T) {
	for _, in := range []string{
		`"quoted"`,
		"db;desc=\"unterminated",
		"db desc",
		"db;desc=\"a\\\"",
		"db;=1",
		"db;de sc=1",
		"a\x00b",
		"db;desc=\"a\nb\"",
	} {
		_, err := Parse(in)
		if err == nil {
			t.Errorf("Parse(%q) expected error", in)
			continue
		}
		if !errors.Is(err, ErrSyntax) {
			t.Errorf("Parse(%q) error %v does not match ErrSyntax", in, err)
		}
		var se *SyntaxError
		if !errors.As(err, &se) || se.Error() == "" {
			t.Errorf("Parse(%q) error %v is not *SyntaxError", in, err)
		}
	}
}

func TestParseHeader(t *testing.T) {
	h := http.Header{}
	h.Add("Server-Timing", "db;dur=1")
	h.Add("Server-Timing", "cache;desc=HIT, app;dur=2")
	got, err := ParseHeader(h)
	if err != nil {
		t.Fatal(err)
	}
	want := []Metric{NewMetric("db", time.Millisecond), Mark("cache", "HIT"), NewMetric("app", 2*time.Millisecond)}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v", got)
	}
	if got, err := ParseHeader(nil); got != nil || err != nil {
		t.Errorf("nil header: %v %v", got, err)
	}
	h.Add("Server-Timing", "\"bad")
	if _, err := ParseHeader(h); err == nil {
		t.Error("expected error")
	}
}

func TestRoundTripFormatParse(t *testing.T) {
	in := []Metric{
		NewMetric("db", 53200*time.Microsecond, "Main query"),
		Mark("cache", "HIT"),
		NewMetric("app", 47500*time.Microsecond),
		Mark("q", `a "b" \ c, d; e`),
		NewMetric("neg", -time.Second),
		NewMetric("tiny", 3*time.Nanosecond),
	}
	s := Format(in)
	got, err := Parse(s)
	if err != nil {
		t.Fatalf("Parse(%q): %v", s, err)
	}
	in[4].Duration = 0
	if !reflect.DeepEqual(got, in) {
		t.Errorf("round trip %q:\n got %#v\nwant %#v", s, got, in)
	}
}

func FuzzParse(f *testing.F) {
	f.Add("db;dur=53, cache;desc=\"HIT\"")
	f.Add(",;=,")
	f.Fuzz(func(t *testing.T, s string) {
		ms, err := Parse(s)
		if err != nil {
			return
		}
		for _, m := range ms {
			if m.Name == "" {
				t.Fatalf("empty name from %q", s)
			}
		}
		_, _ = Parse(Format(ms))
	})
}
