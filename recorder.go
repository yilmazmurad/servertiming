package servertiming

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// Recorder collects Server-Timing metrics. It is safe for concurrent use by
// multiple goroutines.
type Recorder struct {
	mu      sync.Mutex
	metrics []Metric
	max     int // 0 means unlimited
}

// RecorderOption configures a [Recorder].
type RecorderOption func(*Recorder)

// WithRecorderMaxMetrics limits the number of metrics a recorder keeps. Once
// the limit is reached, additional metrics are dropped. A value <= 0 means no
// limit.
func WithRecorderMaxMetrics(n int) RecorderOption {
	return func(r *Recorder) {
		if n > 0 {
			r.max = n
		}
	}
}

// NewRecorder returns an empty recorder.
func NewRecorder(opts ...RecorderOption) *Recorder {
	r := &Recorder{}
	for _, o := range opts {
		if o != nil {
			o(r)
		}
	}
	return r
}

type ctxKey struct{}

// NewContext returns a copy of ctx carrying r. If r is nil, ctx is returned
// unchanged.
func NewContext(ctx context.Context, r *Recorder) context.Context {
	if r == nil {
		return ctx
	}
	return context.WithValue(ctx, ctxKey{}, r)
}

// FromContext returns the recorder stored in ctx by [NewContext], and whether
// one was found.
func FromContext(ctx context.Context) (*Recorder, bool) {
	if ctx == nil {
		return nil, false
	}
	r, ok := ctx.Value(ctxKey{}).(*Recorder)
	return r, ok && r != nil
}

// Add appends m to the recorder. Metrics with invalid names are dropped, as
// are metrics beyond the configured maximum.
func (r *Recorder) Add(m Metric) {
	if r == nil || !ValidName(m.Name) {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.max > 0 && len(r.metrics) >= r.max {
		return
	}
	r.metrics = append(r.metrics, m)
}

// Record adds a metric with the given name and duration. If desc is provided,
// the first element is used as the description.
func (r *Recorder) Record(name string, dur time.Duration, desc ...string) {
	r.Add(NewMetric(name, dur, desc...))
}

// Mark adds a metric with the given name and no duration. If desc is
// provided, the first element is used as the description.
func (r *Recorder) Mark(name string, desc ...string) {
	r.Add(Mark(name, desc...))
}

// Start begins a timed span. Call [Span.Stop] to record it. Start never
// returns nil; calling it on a nil recorder returns a span that does nothing.
func (r *Recorder) Start(name string, desc ...string) *Span {
	return &Span{rec: r, name: name, desc: first(desc), start: time.Now()}
}

// Measure runs fn and records its execution time under name.
func (r *Recorder) Measure(name, desc string, fn func()) {
	s := r.Start(name, desc)
	defer s.Stop()
	fn()
}

// MeasureErr runs fn, records its execution time under name, and returns the
// error returned by fn.
func (r *Recorder) MeasureErr(name, desc string, fn func() error) error {
	s := r.Start(name, desc)
	defer s.Stop()
	return fn()
}

// Metrics returns a copy of the recorded metrics in insertion order.
func (r *Recorder) Metrics() []Metric {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.metrics) == 0 {
		return nil
	}
	out := make([]Metric, len(r.metrics))
	copy(out, r.metrics)
	return out
}

// metricsFrom returns a copy of metrics recorded at index >= from.
func (r *Recorder) metricsFrom(from int) []Metric {
	r.mu.Lock()
	defer r.mu.Unlock()
	if from >= len(r.metrics) {
		return nil
	}
	out := make([]Metric, len(r.metrics)-from)
	copy(out, r.metrics[from:])
	return out
}

// HeaderValue returns the recorded metrics formatted as a Server-Timing
// header value.
func (r *Recorder) HeaderValue() string {
	return Format(r.Metrics())
}

// LogValue implements slog.LogValuer. It returns a group with the attributes
// count, header (the formatted Server-Timing value) and metrics, a group of
// the recorded metrics keyed by metric name in insertion order.
func (r *Recorder) LogValue() slog.Value {
	ms := r.Metrics()
	attrs := make([]slog.Attr, len(ms))
	for i, m := range ms {
		attrs[i] = slog.Attr{Key: m.Name, Value: m.LogValue()}
	}
	return slog.GroupValue(
		slog.Int("count", len(ms)),
		slog.String("header", Format(ms)),
		slog.Attr{Key: "metrics", Value: slog.GroupValue(attrs...)},
	)
}

// Span is a timed operation started by [Recorder.Start] or [Start]. A Span is
// safe for concurrent use. All methods are safe to call on a nil *Span.
type Span struct {
	rec   *Recorder
	name  string
	start time.Time

	mu      sync.Mutex
	desc    string
	stopped bool
	dur     time.Duration
	once    sync.Once
}

// Stop ends the span and records its duration. It returns the elapsed
// duration. Stop is idempotent: later calls return the duration measured by
// the first call and do not record the metric again.
func (s *Span) Stop() time.Duration {
	if s == nil {
		return 0
	}
	s.once.Do(func() {
		d := time.Since(s.start)
		s.mu.Lock()
		s.dur = d
		s.stopped = true
		desc := s.desc
		s.mu.Unlock()
		s.rec.Add(NewMetric(s.name, d, desc))
	})
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dur
}

// WithDescription sets the span description used when the span is recorded.
// If the span has already been stopped, the description is not changed. It
// returns s.
func (s *Span) WithDescription(desc string) *Span {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if !s.stopped {
		s.desc = desc
	}
	s.mu.Unlock()
	return s
}

// Duration returns the elapsed time since the span started, or the duration
// measured by [Span.Stop] if the span has been stopped.
func (s *Span) Duration() time.Duration {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return s.dur
	}
	return time.Since(s.start)
}

// Start begins a timed span on the recorder stored in ctx. If ctx has no
// recorder, the returned span does nothing.
func Start(ctx context.Context, name string, desc ...string) *Span {
	r, _ := FromContext(ctx)
	return r.Start(name, desc...)
}

// Record adds a metric with a duration to the recorder stored in ctx. It does
// nothing if ctx has no recorder.
func Record(ctx context.Context, name string, dur time.Duration, desc ...string) {
	if r, ok := FromContext(ctx); ok {
		r.Record(name, dur, desc...)
	}
}

// MarkContext adds a metric without a duration to the recorder stored in ctx.
// It does nothing if ctx has no recorder. It is the context-aware counterpart
// of [Recorder.Mark]; it cannot be named Mark because [Mark] is the metric
// constructor.
func MarkContext(ctx context.Context, name string, desc ...string) {
	if r, ok := FromContext(ctx); ok {
		r.Mark(name, desc...)
	}
}
