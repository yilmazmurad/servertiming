// Package servertiming is a zero-dependency library for the W3C
// Server-Timing and Timing-Allow-Origin HTTP response headers
// (https://www.w3.org/TR/server-timing/).
//
// It provides:
//
//   - A [Metric] type with spec-compliant serialization ([Format]) and
//     validation ([Metric.Validate], [ValidName]).
//   - A full parser ([Parse], [ParseHeader]) for Server-Timing header values.
//   - A concurrency-safe [Recorder] stored in a [context.Context], with
//     timed [Span]s and package-level helpers ([Start], [Record], [MarkContext])
//     that are no-ops when no recorder is present.
//   - [Middleware] for net/http that creates a recorder per request and emits
//     the Server-Timing header, optionally as HTTP trailers for streaming
//     responses, with Timing-Allow-Origin support.
//   - A client [Transport] that parses upstream Server-Timing metrics and can
//     forward them into the request context's recorder.
//   - log/slog integration through slog.LogValuer on [Metric] and [*Recorder].
//
// # Naming note
//
// The metric constructor without a duration is named [Mark]. Because Go does
// not allow overloading, the package-level context helper that records a
// duration-less metric is named [MarkContext]; the recorder method keeps the
// name [Recorder.Mark].
package servertiming
