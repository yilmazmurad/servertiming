package servertiming_test

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/yilmazmurad/servertiming"
)

func ExampleFormat() {
	metrics := []servertiming.Metric{
		servertiming.NewMetric("db", 53200*time.Microsecond, "Main query"),
		servertiming.Mark("cache", "HIT"),
		servertiming.NewMetric("app", 47500*time.Microsecond),
	}
	fmt.Println(servertiming.Format(metrics))
	// Output: db;dur=53.2;desc="Main query", cache;desc=HIT, app;dur=47.5
}

func ExampleParse() {
	metrics, err := servertiming.Parse(`db;dur=53.2;desc="Main query", cache;desc=HIT`)
	if err != nil {
		panic(err)
	}
	for _, m := range metrics {
		fmt.Printf("%s dur=%v desc=%q\n", m.Name, m.Duration, m.Description)
	}
	// Output:
	// db dur=53.2ms desc="Main query"
	// cache dur=0s desc="HIT"
}

func ExampleMiddleware() {
	mux := http.NewServeMux()
	mux.HandleFunc("/users", func(w http.ResponseWriter, r *http.Request) {
		// Time a unit of work with a span.
		span := servertiming.Start(r.Context(), "db", "load users")
		time.Sleep(time.Millisecond)
		span.Stop()

		// Record a known duration or a duration-less marker.
		servertiming.Record(r.Context(), "render", 2*time.Millisecond)
		servertiming.MarkContext(r.Context(), "cache", "HIT")

		fmt.Fprintln(w, "[]")
	})

	handler := servertiming.Middleware(
		servertiming.WithTotalMetric("total"),
		servertiming.WithTimingAllowOrigin("*"),
	)(mux)

	http.ListenAndServe(":8080", handler)
}

func ExampleRecorder_Measure() {
	rec := servertiming.NewRecorder()
	rec.Measure("work", "", func() {
		time.Sleep(time.Millisecond)
	})
	fmt.Println(rec.Metrics()[0].Name)
	// Output: work
}

func ExampleMiddleware_trailers() {
	// Streaming handlers can send metrics recorded after the headers as
	// HTTP trailers.
	handler := servertiming.Middleware(
		servertiming.WithTrailers(true),
		servertiming.WithTotalMetric("total"),
	)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "part 1\n")
		http.NewResponseController(w).Flush()

		span := servertiming.Start(r.Context(), "part2")
		fmt.Fprint(w, "part 2\n")
		span.Stop() // sent as a Server-Timing trailer
	}))

	http.ListenAndServe(":8080", handler)
}

func ExampleTransport() {
	client := &http.Client{
		Transport: &servertiming.Transport{
			ForwardToContext: true, // copy upstream metrics into the request's Recorder
			Prefix:           "api_",
			RecordRoundTrip:  "api_rtt",
		},
	}

	rec := servertiming.NewRecorder()
	ctx := servertiming.NewContext(context.Background(), rec)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.example.com/data", nil)
	if resp, err := client.Do(req); err == nil {
		resp.Body.Close()
	}
	fmt.Println(rec.HeaderValue())
}

func ExampleMetric_LogValue() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey {
				return slog.Attr{}
			}
			return a
		},
	}))
	logger.Info("timing", "metric", servertiming.NewMetric("db", 1500*time.Microsecond, "users"))
	// Output: level=INFO msg=timing metric.name=db metric.dur_ms=1.5 metric.desc=users
}
