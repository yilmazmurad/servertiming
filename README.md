[Türkçe](README.tr.md)

# servertiming

[![CI](https://github.com/yilmazmurad/servertiming/actions/workflows/ci.yml/badge.svg)](https://github.com/yilmazmurad/servertiming/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/yilmazmurad/servertiming.svg)](https://pkg.go.dev/github.com/yilmazmurad/servertiming)
[![Go Version](https://img.shields.io/github/go-mod/go-version/yilmazmurad/servertiming)](go.mod)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

Zero-dependency Go library for the W3C [Server-Timing](https://www.w3.org/TR/server-timing/)
and `Timing-Allow-Origin` HTTP headers. Server-Timing lets a server send backend
performance metrics (database time, cache hits, total time, …) that browsers show in
DevTools and expose through the Resource Timing API.

Requires Go 1.23 or later and uses only the standard library.

## Features

- 📐 **Spec-compliant serializer**: RFC 9110 token validation for metric names, clean
  millisecond decimals (no scientific notation, no trailing zeros, negative values
  clamped to 0), descriptions emitted as tokens or escaped quoted-strings.
- 🔍 **Full parser**: multiple metrics, multiple header lines, case-insensitive `dur`
  and `desc`, quoted-string unescaping, unknown parameters ignored, empty list
  elements tolerated.
- 🧵 **Context recorder and spans**: concurrency-safe `Recorder` stored in
  `context.Context`, timed `Span`s with idempotent `Stop`, `Measure`/`MeasureErr`
  helpers, optional metric cap. Package-level helpers are no-ops when no recorder is
  present.
- 🌐 **net/http middleware**: per-request recorder, total handler time,
  `Timing-Allow-Origin`, per-request `AllowFunc` gate, HTTP trailers for streaming
  responses, metric cap. The wrapped `ResponseWriter` implements `Unwrap`, so
  `http.ResponseController` keeps working.
- 🔁 **Client RoundTripper**: parse upstream `Server-Timing`, forward metrics into the
  request context's recorder (optionally prefixed), record client-side round-trip
  time, callback hook.
- 🪵 **log/slog**: `Metric` and `*Recorder` implement `slog.LogValuer`.

## Installation

```sh
go get github.com/yilmazmurad/servertiming
```

## Usage

### Middleware

```go
mux := http.NewServeMux()
mux.HandleFunc("/users", func(w http.ResponseWriter, r *http.Request) {
    span := servertiming.Start(r.Context(), "db", "load users")
    users := loadUsers(r.Context())
    span.Stop()

    servertiming.MarkContext(r.Context(), "cache", "HIT")
    json.NewEncoder(w).Encode(users)
})

handler := servertiming.Middleware(
    servertiming.WithTotalMetric("total"),
    servertiming.WithTimingAllowOrigin("*"),
)(mux)

http.ListenAndServe(":8080", handler)
```

Response header:

```http
Server-Timing: db;dur=12.4;desc="load users", cache;desc=HIT, total;dur=13.1
Timing-Allow-Origin: *
```

Other options:

```go
servertiming.Middleware(
    // Only expose timings to debug requests.
    servertiming.WithAllowFunc(func(r *http.Request) bool {
        return r.Header.Get("X-Debug") == "1"
    }),
    servertiming.WithMaxMetrics(20),
)
```

Without trailers, `WithTotalMetric` buffers the response body (up to 1 MiB, or until
the handler flushes) so the total time can still be written in the headers.

### Spans and manual recorders

```go
rec := servertiming.NewRecorder(servertiming.WithRecorderMaxMetrics(50))
ctx := servertiming.NewContext(r.Context(), rec)

span := servertiming.Start(ctx, "render")
render()
span.WithDescription("template") // only applied if set before Stop
span.Stop()                      // idempotent

_ = rec.MeasureErr("save", "", func() error { return save() })

w.Header().Set("Server-Timing", rec.HeaderValue())
```

### Streaming responses with trailers

```go
handler := servertiming.Middleware(
    servertiming.WithTrailers(true),
    servertiming.WithTotalMetric("total"),
)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
    fmt.Fprintln(w, "part 1")
    http.NewResponseController(w).Flush() // headers are sent here

    span := servertiming.Start(r.Context(), "part2")
    fmt.Fprintln(w, "part 2")
    span.Stop() // delivered as a Server-Timing trailer
}))
```

Metrics recorded before the headers are sent go into the `Server-Timing` header;
metrics recorded afterwards (including `total`) are sent as a `Server-Timing`
trailer. Trailers are delivered for chunked HTTP/1.1 and HTTP/2 responses.

### Forwarding upstream metrics with a RoundTripper

```go
client := &http.Client{
    Transport: &servertiming.Transport{
        ForwardToContext: true,   // copy upstream metrics into the request's Recorder
        Prefix:           "api_", // api_db;dur=...
        RecordRoundTrip:  "api_rtt",
        OnMetrics: func(req *http.Request, resp *http.Response, m []servertiming.Metric) {
            log.Printf("%s: %s", req.URL, servertiming.Format(m))
        },
    },
}
```

When the client is called with the incoming request's context inside the middleware,
upstream timings show up in your own `Server-Timing` header.

### Parsing

```go
metrics, err := servertiming.Parse(`db;dur=53.2;desc="Main query", cache;desc=HIT`)
all, err := servertiming.ParseHeader(resp.Header) // all Server-Timing lines
```

### Logging with slog

```go
rec, _ := servertiming.FromContext(r.Context())
slog.Info("request timings", "timing", rec)
slog.Info("metric", "m", servertiming.NewMetric("db", 1500*time.Microsecond))
```

## Naming note

The metric constructor without a duration is `Mark`. Because Go has no overloading,
the package-level context helper that records a duration-less metric is named
`MarkContext`. The recorder method is `Recorder.Mark`.

## Testing

```sh
gofmt -l .
go vet ./...
go test -race -cover ./...
```

## License

[MIT](LICENSE) © 2026 Murat Yılmaz
