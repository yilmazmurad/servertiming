package servertiming

import (
	"net/http"
	"time"
)

// Transport is an [http.RoundTripper] that inspects the Server-Timing headers
// of upstream responses.
//
// The zero value is ready to use and sends requests with
// [http.DefaultTransport]. Transport does not modify the response.
type Transport struct {
	// Base is the underlying RoundTripper. If nil, [http.DefaultTransport]
	// is used.
	Base http.RoundTripper

	// ForwardToContext, if true, appends the parsed upstream metrics to the
	// [Recorder] stored in the request context, if any.
	ForwardToContext bool

	// Prefix is prepended to the names of metrics forwarded to the context
	// recorder, for example "upstream_". It is ignored when
	// ForwardToContext is false.
	Prefix string

	// RecordRoundTrip, if non-empty, is the name of a metric under which the
	// client-side round-trip duration (including reading the response
	// headers) is recorded in the context recorder. The round trip is
	// recorded even if it fails with an error.
	RecordRoundTrip string

	// OnMetrics, if non-nil, is called with the request, the response and
	// the parsed upstream metrics after a successful round trip. metrics is
	// nil if the response has no Server-Timing header. OnMetrics is not
	// called if the header fails to parse or the round trip returns an
	// error.
	OnMetrics func(req *http.Request, resp *http.Response, metrics []Metric)
}

// RoundTrip implements [http.RoundTripper].
func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.Base
	if base == nil {
		base = http.DefaultTransport
	}
	start := time.Now()
	resp, err := base.RoundTrip(req)
	elapsed := time.Since(start)

	rec, hasRec := FromContext(req.Context())
	if t.RecordRoundTrip != "" && hasRec {
		rec.Record(t.RecordRoundTrip, elapsed)
	}
	if err != nil || resp == nil {
		return resp, err
	}
	if !t.ForwardToContext && t.OnMetrics == nil {
		return resp, nil
	}
	metrics, perr := ParseHeader(resp.Header)
	if perr != nil {
		return resp, nil
	}
	if t.ForwardToContext && hasRec {
		for _, m := range metrics {
			if t.Prefix != "" {
				m.Name = t.Prefix + m.Name
			}
			rec.Add(m)
		}
	}
	if t.OnMetrics != nil {
		t.OnMetrics(req, resp, metrics)
	}
	return resp, nil
}

var _ http.RoundTripper = (*Transport)(nil)
