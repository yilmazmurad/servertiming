package servertiming

import (
	"bufio"
	"net"
	"net/http"
	"strings"
	"time"
)

// Option configures [Middleware].
type Option func(*config)

type config struct {
	totalMetric string
	tao         []string
	taoSet      bool
	allow       func(*http.Request) bool
	trailers    bool
	maxMetrics  int
}

// WithTotalMetric makes the middleware record the total time spent in the
// wrapped handler under the given metric name (for example "total" or "app").
// If name is not a valid metric name, the option has no effect. When trailers
// are enabled and the response headers have already been sent, the total
// metric is sent as a trailer.
func WithTotalMetric(name string) Option {
	return func(c *config) {
		if ValidName(name) {
			c.totalMetric = name
		}
	}
}

// WithTimingAllowOrigin sets the Timing-Allow-Origin response header to the
// given origins (comma-separated), for example "*" or
// "https://example.com". It allows cross-origin scripts to read the timing
// information through the Resource Timing API. The header is only set when
// the Server-Timing header is allowed to be emitted.
func WithTimingAllowOrigin(origins ...string) Option {
	return func(c *config) {
		clean := make([]string, 0, len(origins))
		for _, o := range origins {
			o = strings.TrimSpace(stripCTL(o))
			if o != "" {
				clean = append(clean, o)
			}
		}
		if len(clean) > 0 {
			c.tao = clean
			c.taoSet = true
		}
	}
}

// WithAllowFunc sets a function that decides, per request, whether the
// Server-Timing and Timing-Allow-Origin headers are emitted. The recorder is
// still installed in the request context, so metrics can be collected and
// logged regardless. A nil function allows all requests.
func WithAllowFunc(fn func(*http.Request) bool) Option {
	return func(c *config) { c.allow = fn }
}

// WithTrailers enables HTTP trailers. When enabled, the middleware announces
// "Trailer: Server-Timing" before the headers are sent, and metrics recorded
// after the headers have been sent (for example while streaming a response)
// are written as the Server-Timing trailer when the handler returns. Metrics
// recorded before the headers are sent are still sent in the header.
//
// Trailers are delivered only for chunked HTTP/1.1 or HTTP/2 responses; a
// response with an explicit Content-Length cannot carry trailers.
func WithTrailers(enabled bool) Option {
	return func(c *config) { c.trailers = enabled }
}

// WithMaxMetrics limits the number of metrics recorded per request. A value
// <= 0 means no limit.
func WithMaxMetrics(n int) Option {
	return func(c *config) { c.maxMetrics = n }
}

// Middleware returns net/http middleware that attaches a new [Recorder] to
// each request's context and writes the recorded metrics as a Server-Timing
// response header when the response headers are sent, or when the handler
// returns if nothing was written. Existing Server-Timing header values are
// preserved; the new metrics are appended as an additional header line.
//
// The ResponseWriter passed to the handler implements Unwrap, so
// [http.ResponseController] can reach the underlying writer's Flusher,
// Hijacker and deadline methods. It also implements [http.Flusher],
// [http.Hijacker] and io.ReaderFrom is deliberately not implemented, so copies go through Write.
func Middleware(opts ...Option) func(http.Handler) http.Handler {
	var cfg config
	for _, o := range opts {
		if o != nil {
			o(&cfg)
		}
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var ropts []RecorderOption
			if cfg.maxMetrics > 0 {
				ropts = append(ropts, WithRecorderMaxMetrics(cfg.maxMetrics))
			}
			rec := NewRecorder(ropts...)
			allowed := cfg.allow == nil || cfg.allow(r)
			rw := &responseWriter{ResponseWriter: w, rec: rec, cfg: &cfg, allowed: allowed}
			if allowed && cfg.trailers {
				announceTrailer(w.Header(), "Server-Timing")
			}
			// Without trailers, the total metric can only be sent if the
			// headers are still unsent when the handler returns. Buffer the
			// response body until then, unless the handler flushes.
			rw.buffering = allowed && cfg.totalMetric != "" && !cfg.trailers
			start := time.Now()
			defer func() {
				if cfg.totalMetric != "" {
					rec.Record(cfg.totalMetric, time.Since(start))
				}
				rw.finish()
			}()
			next.ServeHTTP(rw, r.WithContext(NewContext(r.Context(), rec)))
		})
	}
}

func announceTrailer(h http.Header, name string) {
	for _, v := range h.Values("Trailer") {
		for _, part := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), name) {
				return
			}
		}
	}
	h.Add("Trailer", name)
}

// responseWriter wraps the handler's ResponseWriter to inject timing headers
// before the headers are committed.
type responseWriter struct {
	http.ResponseWriter
	rec     *Recorder
	cfg     *config
	allowed bool

	wroteHeader bool // final (>= 200) headers committed or hijacked
	headerCount int  // metrics already emitted in the header
	hijacked    bool

	buffering  bool
	wroteFinal bool // handler called WriteHeader with a final status
	status     int
	buf        []byte
	wroteBodyN bool
}

// maxBuffer is the largest response body buffered while waiting for the
// total metric. Larger responses are flushed through.
const maxBuffer = 1 << 20

// bufferActive reports whether writes are currently being buffered.
func (w *responseWriter) bufferActive() bool {
	return w.buffering && !w.wroteHeader && !w.hijacked
}

// releaseBuffer writes the buffered status and body to the underlying writer,
// committing the timing headers first.
func (w *responseWriter) releaseBuffer() {
	w.commit()
	if w.wroteFinal {
		w.ResponseWriter.WriteHeader(w.status)
	}
	if len(w.buf) > 0 {
		_, _ = w.ResponseWriter.Write(w.buf)
		w.buf = nil
	} else if w.wroteBodyN && !w.wroteFinal {
		_, _ = w.ResponseWriter.Write(nil)
	}
	w.buffering = false
}

// Unwrap returns the underlying ResponseWriter for [http.ResponseController].
func (w *responseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// commit emits the timing headers. It must be called before the underlying
// headers are written.
func (w *responseWriter) commit() {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	if w.hijacked || !w.allowed {
		return
	}
	h := w.ResponseWriter.Header()
	ms := w.rec.Metrics()
	w.headerCount = len(ms)
	if v := Format(ms); v != "" {
		h.Add("Server-Timing", v)
	}
	if w.cfg.taoSet {
		h.Set("Timing-Allow-Origin", strings.Join(w.cfg.tao, ", "))
	}
}

func (w *responseWriter) WriteHeader(code int) {
	if code >= 200 && w.bufferActive() {
		if !w.wroteFinal {
			w.wroteFinal = true
			w.status = code
		}
		return
	}
	if code >= 200 {
		w.commit()
	}
	w.ResponseWriter.WriteHeader(code)
	if code >= 200 {
		w.wroteHeader = true
	}
}

func (w *responseWriter) Write(b []byte) (int, error) {
	if w.bufferActive() {
		w.wroteBodyN = true
		if len(w.buf)+len(b) <= maxBuffer {
			w.buf = append(w.buf, b...)
			return len(b), nil
		}
		w.releaseBuffer()
		return w.ResponseWriter.Write(b)
	}
	w.commit()
	return w.ResponseWriter.Write(b)
}

// Flush implements [http.Flusher]. Flushing commits the headers.
func (w *responseWriter) Flush() {
	if w.bufferActive() {
		w.releaseBuffer()
	}
	w.commit()
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
		return
	}
	_ = http.NewResponseController(w.ResponseWriter).Flush()
}

// Hijack implements [http.Hijacker].
func (w *responseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hj, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		conn, rw, err := http.NewResponseController(w.ResponseWriter).Hijack()
		if err == nil {
			w.hijacked = true
			w.wroteHeader = true
		}
		return conn, rw, err
	}
	if w.bufferActive() {
		w.releaseBuffer()
	}
	conn, rw, err := hj.Hijack()
	if err == nil {
		w.hijacked = true
		w.wroteHeader = true
	}
	return conn, rw, err
}

// finish is called after the handler returns (including on panic).
func (w *responseWriter) finish() {
	if w.hijacked {
		return
	}
	if w.bufferActive() {
		if !w.allowed {
			w.releaseBuffer()
			return
		}
		// Headers are still unsent, so the total metric fits in them.
		w.commit()
		if w.wroteFinal {
			w.ResponseWriter.WriteHeader(w.status)
		}
		if len(w.buf) > 0 {
			_, _ = w.ResponseWriter.Write(w.buf)
			w.buf = nil
		} else if w.wroteBodyN && !w.wroteFinal {
			_, _ = w.ResponseWriter.Write(nil)
		}
		w.buffering = false
		return
	}
	if !w.allowed {
		return
	}
	if !w.wroteHeader {
		// Nothing written yet: headers can still carry all metrics.
		if w.cfg.trailers {
			// No trailer will be needed; drop the announcement so that
			// net/http does not repeat the header metrics as a trailer
			// and can still compute Content-Length.
			removeTrailerAnnouncement(w.ResponseWriter.Header(), "Server-Timing")
		}
		w.commit()
		return
	}
	if !w.cfg.trailers {
		return
	}
	h := w.ResponseWriter.Header()
	// The headers are already sent. Drop the Server-Timing header values
	// from the map so net/http does not resend them as declared trailers.
	h.Del("Server-Timing")
	rest := w.rec.metricsFrom(w.headerCount)
	if v := Format(rest); v != "" {
		h.Add(http.TrailerPrefix+"Server-Timing", v)
	}
}

// removeTrailerAnnouncement removes name from the Trailer header, keeping
// any other announced trailer names.
func removeTrailerAnnouncement(h http.Header, name string) {
	vals := h.Values("Trailer")
	if len(vals) == 0 {
		return
	}
	var keep []string
	for _, v := range vals {
		for _, part := range strings.Split(v, ",") {
			part = strings.TrimSpace(part)
			if part != "" && !strings.EqualFold(part, name) {
				keep = append(keep, part)
			}
		}
	}
	h.Del("Trailer")
	for _, k := range keep {
		h.Add("Trailer", k)
	}
}

// Ensure interfaces are satisfied at compile time.
var (
	_ http.ResponseWriter                       = (*responseWriter)(nil)
	_ http.Flusher                              = (*responseWriter)(nil)
	_ http.Hijacker                             = (*responseWriter)(nil)
	_ interface{ Unwrap() http.ResponseWriter } = (*responseWriter)(nil)
)
