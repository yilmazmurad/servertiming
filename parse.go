package servertiming

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// ErrSyntax is returned by [Parse] and [ParseHeader] when a header value is
// not syntactically valid.
var ErrSyntax = errors.New("servertiming: invalid Server-Timing syntax")

// SyntaxError describes a syntax error at a byte offset in the header value.
type SyntaxError struct {
	Offset int
	Msg    string
}

func (e *SyntaxError) Error() string {
	return fmt.Sprintf("servertiming: invalid Server-Timing syntax at offset %d: %s", e.Offset, e.Msg)
}

// Unwrap makes SyntaxError match [ErrSyntax] with errors.Is.
func (e *SyntaxError) Unwrap() error { return ErrSyntax }

// Parse parses a Server-Timing header value into metrics.
//
// The parser accepts a comma-separated list of metrics, each optionally
// followed by ";"-separated parameters. Parameter names "dur" and "desc" are
// matched case-insensitively; unknown parameters are ignored as required by
// the specification. If a parameter appears more than once, the first
// occurrence wins. Quoted-string values are unescaped. Empty list elements
// (for example a trailing comma) are skipped. An empty or whitespace-only
// header yields a nil slice and no error.
func Parse(header string) ([]Metric, error) {
	p := &parser{s: header}
	var metrics []Metric
	for {
		p.skipOWS()
		if p.eof() {
			break
		}
		if p.s[p.i] == ',' {
			p.i++ // empty list element
			continue
		}
		m, err := p.metric()
		if err != nil {
			return nil, err
		}
		metrics = append(metrics, m)
		p.skipOWS()
		if p.eof() {
			break
		}
		if p.s[p.i] != ',' {
			return nil, p.errf("expected ',' or end of header")
		}
		p.i++
	}
	return metrics, nil
}

// ParseHeader parses and concatenates all Server-Timing header lines in h, in
// order. If h is nil or contains no Server-Timing header, it returns a nil
// slice and no error.
func ParseHeader(h http.Header) ([]Metric, error) {
	var all []Metric
	for _, v := range h.Values("Server-Timing") {
		ms, err := Parse(v)
		if err != nil {
			return nil, err
		}
		all = append(all, ms...)
	}
	return all, nil
}

type parser struct {
	s string
	i int
}

func (p *parser) eof() bool { return p.i >= len(p.s) }

func (p *parser) errf(msg string) error { return &SyntaxError{Offset: p.i, Msg: msg} }

func (p *parser) skipOWS() {
	for !p.eof() && (p.s[p.i] == ' ' || p.s[p.i] == '\t') {
		p.i++
	}
}

func (p *parser) token() string {
	start := p.i
	for !p.eof() && isTChar(p.s[p.i]) {
		p.i++
	}
	return p.s[start:p.i]
}

func (p *parser) metric() (Metric, error) {
	name := p.token()
	if name == "" {
		return Metric{}, p.errf("expected metric name")
	}
	m := Metric{Name: name}
	var seenDur, seenDesc bool
	for {
		p.skipOWS()
		if p.eof() || p.s[p.i] != ';' {
			break
		}
		p.i++
		p.skipOWS()
		pname := p.token()
		if pname == "" {
			// Allow empty parameters such as "a;;b" or a trailing ";".
			if p.eof() || p.s[p.i] == ';' || p.s[p.i] == ',' {
				continue
			}
			return Metric{}, p.errf("expected parameter name")
		}
		p.skipOWS()
		var (
			value  string
			hasVal bool
		)
		if !p.eof() && p.s[p.i] == '=' {
			p.i++
			p.skipOWS()
			v, err := p.value()
			if err != nil {
				return Metric{}, err
			}
			value, hasVal = v, true
			p.skipOWS()
		}
		switch strings.ToLower(pname) {
		case "dur":
			if seenDur {
				continue
			}
			seenDur = true
			if !hasVal {
				continue
			}
			if d, ok := parseMillis(value); ok {
				m.Duration = d
				m.HasDuration = true
			}
		case "desc":
			if seenDesc {
				continue
			}
			seenDesc = true
			if hasVal {
				m.Description = value
			}
		}
	}
	return m, nil
}

// value reads a token or a quoted-string. Parameter values may also be empty.
func (p *parser) value() (string, error) {
	if p.eof() || p.s[p.i] == ';' || p.s[p.i] == ',' {
		return "", nil
	}
	if p.s[p.i] == '"' {
		return p.quoted()
	}
	start := p.i
	// Accept any non-delimiter bytes for forward compatibility.
	for !p.eof() {
		c := p.s[p.i]
		if c == ';' || c == ',' || c == ' ' || c == '\t' {
			break
		}
		p.i++
	}
	return p.s[start:p.i], nil
}

func (p *parser) quoted() (string, error) {
	p.i++ // opening quote
	var b strings.Builder
	for !p.eof() {
		c := p.s[p.i]
		switch {
		case c == '"':
			p.i++
			return b.String(), nil
		case c == '\\':
			p.i++
			if p.eof() {
				return "", p.errf("unterminated quoted-pair")
			}
			n := p.s[p.i]
			if isCTL(n) && n != '\t' {
				return "", p.errf("invalid quoted-pair")
			}
			b.WriteByte(n)
			p.i++
		case isCTL(c) && c != '\t':
			return "", p.errf("control character in quoted-string")
		default:
			b.WriteByte(c)
			p.i++
		}
	}
	return "", p.errf("unterminated quoted-string")
}

// parseMillis parses a decimal number of milliseconds. It rejects values that
// are not valid decimals (including NaN, Inf, hex floats and exponents are
// accepted only if they parse as a finite float, matching lenient receivers).
func parseMillis(v string) (time.Duration, bool) {
	if v == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	if f <= 0 {
		return 0, true
	}
	ns := f * float64(time.Millisecond)
	if ns >= math.MaxInt64 {
		return time.Duration(math.MaxInt64), true
	}
	return time.Duration(math.Round(ns)), true
}
