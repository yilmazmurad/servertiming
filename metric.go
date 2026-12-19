package servertiming

import (
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"
)

// Metric is a single Server-Timing metric.
//
// A metric is serialized as its name, optionally followed by a duration
// parameter (dur) and a description parameter (desc):
//
//	db;dur=53.2;desc="Main query"
//	cache;desc=HIT
//	miss
type Metric struct {
	// Name is the metric name. It must be a valid RFC 9110 token.
	Name string
	// Duration is the metric duration. It is only serialized when
	// HasDuration is true.
	Duration time.Duration
	// HasDuration reports whether the metric carries a duration. It
	// distinguishes a missing dur parameter from an explicit dur=0.
	HasDuration bool
	// Description is an optional human-readable description.
	Description string
}

// Errors returned by validation.
var (
	// ErrInvalidName is returned when a metric name is empty or not a valid
	// RFC 9110 token.
	ErrInvalidName = errors.New("servertiming: invalid metric name")
)

// NewMetric returns a metric with the given name and duration. If desc is
// provided, the first element is used as the description.
func NewMetric(name string, dur time.Duration, desc ...string) Metric {
	return Metric{Name: name, Duration: dur, HasDuration: true, Description: first(desc)}
}

// Mark returns a metric with the given name and no duration, for example
// cache;desc="HIT". If desc is provided, the first element is used as the
// description.
func Mark(name string, desc ...string) Metric {
	return Metric{Name: name, Description: first(desc)}
}

func first(s []string) string {
	if len(s) == 0 {
		return ""
	}
	return s[0]
}

// isTChar reports whether c is an RFC 9110 tchar.
func isTChar(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	}
	switch c {
	case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		return true
	}
	return false
}

// ValidName reports whether name is a valid Server-Timing metric name, that
// is, a non-empty RFC 9110 token.
func ValidName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		if !isTChar(name[i]) {
			return false
		}
	}
	return true
}

// isToken reports whether s is a non-empty RFC 9110 token.
func isToken(s string) bool { return ValidName(s) }

// Validate checks that the metric name is a valid RFC 9110 token. It returns
// an error wrapping [ErrInvalidName] otherwise.
func (m Metric) Validate() error {
	if !ValidName(m.Name) {
		return &InvalidNameError{Name: m.Name}
	}
	return nil
}

// InvalidNameError is returned by [Metric.Validate] for an invalid metric name.
type InvalidNameError struct {
	Name string
}

func (e *InvalidNameError) Error() string {
	return "servertiming: invalid metric name " + strconv.Quote(e.Name)
}

// Unwrap makes InvalidNameError match [ErrInvalidName] with errors.Is.
func (e *InvalidNameError) Unwrap() error { return ErrInvalidName }

// isCTL reports whether c is a control character (CTL, including DEL).
func isCTL(c byte) bool { return c < 0x20 || c == 0x7f }

// stripCTL removes control characters from s.
func stripCTL(s string) string {
	clean := true
	for i := 0; i < len(s); i++ {
		if isCTL(s[i]) {
			clean = false
			break
		}
	}
	if clean {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if !isCTL(s[i]) {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// formatMillis formats d in milliseconds as a decimal without scientific
// notation and without unnecessary trailing zeros. Negative durations are
// clamped to zero. The result has at most nanosecond precision (6 decimals).
func formatMillis(d time.Duration) string {
	if d <= 0 {
		return "0"
	}
	ns := int64(d)
	whole := ns / 1_000_000
	frac := ns % 1_000_000
	if frac == 0 {
		return strconv.FormatInt(whole, 10)
	}
	f := strconv.FormatInt(frac+1_000_000, 10)[1:] // zero-padded 6 digits
	f = strings.TrimRight(f, "0")
	return strconv.FormatInt(whole, 10) + "." + f
}

// appendParamValue appends v as a token if it is a valid token, otherwise as a
// quoted-string with backslash and double quote escaped. Control characters
// are stripped.
func appendParamValue(b []byte, v string) []byte {
	v = stripCTL(v)
	if isToken(v) {
		return append(b, v...)
	}
	b = append(b, '"')
	for i := 0; i < len(v); i++ {
		c := v[i]
		if c == '\\' || c == '"' {
			b = append(b, '\\')
		}
		b = append(b, c)
	}
	return append(b, '"')
}

// appendTo appends the serialized metric to b. The caller must ensure the
// name is valid.
func (m Metric) appendTo(b []byte) []byte {
	b = append(b, m.Name...)
	if m.HasDuration {
		b = append(b, ";dur="...)
		b = append(b, formatMillis(m.Duration)...)
	}
	if m.Description != "" && stripCTL(m.Description) != "" {
		b = append(b, ";desc="...)
		b = appendParamValue(b, m.Description)
	}
	return b
}

// String returns the serialized metric, or an empty string if the metric name
// is invalid.
func (m Metric) String() string {
	if !ValidName(m.Name) {
		return ""
	}
	return string(m.appendTo(nil))
}

// Format serializes metrics as a Server-Timing header value, separated by
// ", ". Metrics with invalid names are skipped. It returns an empty string if
// no metric can be serialized.
func Format(metrics []Metric) string {
	var b []byte
	n := 0
	for _, m := range metrics {
		if !ValidName(m.Name) {
			continue
		}
		if n > 0 {
			b = append(b, ", "...)
		}
		b = m.appendTo(b)
		n++
	}
	return string(b)
}

// LogValue implements slog.LogValuer. It returns a group with the attributes
// name, and, when present, dur_ms and desc.
func (m Metric) LogValue() slog.Value {
	attrs := make([]slog.Attr, 0, 3)
	attrs = append(attrs, slog.String("name", m.Name))
	if m.HasDuration {
		ms := float64(m.Duration) / float64(time.Millisecond)
		if ms < 0 {
			ms = 0
		}
		attrs = append(attrs, slog.Float64("dur_ms", ms))
	}
	if m.Description != "" {
		attrs = append(attrs, slog.String("desc", m.Description))
	}
	return slog.GroupValue(attrs...)
}
