package servertiming

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func get(t *testing.T, h http.Handler) (*http.Response, string) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(b)
}

func TestBufferedTotalMetric(t *testing.T) {
	cases := []struct {
		name    string
		handler http.HandlerFunc
		status  int
		body    string
	}{
		{"implicit write", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "hello") }, 200, "hello"},
		{"explicit status", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(201); fmt.Fprint(w, "created") }, 201, "created"},
		{"status only", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(404) }, 404, ""},
		{"double status", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(404); w.WriteHeader(500) }, 404, ""},
		{"empty write", func(w http.ResponseWriter, r *http.Request) { w.Write(nil) }, 200, ""},
		{"nothing", func(w http.ResponseWriter, r *http.Request) {}, 200, ""},
		{"informational", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(103)
			w.WriteHeader(202)
			fmt.Fprint(w, "acc")
		}, 202, "acc"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := Middleware(WithTotalMetric("total"))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				MarkContext(r.Context(), "cache", "HIT")
				tc.handler(w, r)
			}))
			resp, body := get(t, h)
			if resp.StatusCode != tc.status || body != tc.body {
				t.Errorf("status %d body %q", resp.StatusCode, body)
			}
			if got := resp.Header.Get("Server-Timing"); !strings.HasPrefix(got, "cache;desc=HIT, total;dur=") {
				t.Errorf("Server-Timing = %q", got)
			}
			if tc.body != "" && resp.ContentLength != int64(len(tc.body)) {
				t.Errorf("ContentLength = %d", resp.ContentLength)
			}
		})
	}
}

func TestBufferedFlushReleases(t *testing.T) {
	h := Middleware(WithTotalMetric("total"))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		MarkContext(r.Context(), "a")
		fmt.Fprint(w, "x")
		w.(http.Flusher).Flush()
		MarkContext(r.Context(), "late")
		fmt.Fprint(w, "y")
	}))
	resp, body := get(t, h)
	if body != "xy" {
		t.Errorf("body %q", body)
	}
	if got := resp.Header.Get("Server-Timing"); got != "a" {
		t.Errorf("Server-Timing = %q", got)
	}
}

func TestBufferedLargeBody(t *testing.T) {
	big := strings.Repeat("a", maxBuffer+10)
	h := Middleware(WithTotalMetric("total"))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		MarkContext(r.Context(), "a")
		io.WriteString(w, big[:100])
		io.WriteString(w, big[100:])
		io.WriteString(w, "tail")
	}))
	resp, body := get(t, h)
	if body != big+"tail" {
		t.Errorf("body len %d", len(body))
	}
	if got := resp.Header.Get("Server-Timing"); got != "a" {
		t.Errorf("Server-Timing = %q", got)
	}
}

func TestBufferedNotAllowed(t *testing.T) {
	h := Middleware(WithTotalMetric("total"), WithAllowFunc(func(*http.Request) bool { return false }))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(203)
		fmt.Fprint(w, "z")
	}))
	resp, body := get(t, h)
	if resp.StatusCode != 203 || body != "z" || resp.Header.Get("Server-Timing") != "" {
		t.Errorf("status %d body %q header %q", resp.StatusCode, body, resp.Header.Get("Server-Timing"))
	}

	// Not allowed and handler writes nothing.
	h = Middleware(WithTotalMetric("total"), WithAllowFunc(func(*http.Request) bool { return false }))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	resp, _ = get(t, h)
	if resp.StatusCode != 200 || resp.Header.Get("Server-Timing") != "" {
		t.Errorf("status %d header %q", resp.StatusCode, resp.Header.Get("Server-Timing"))
	}
}

func TestBufferedHijack(t *testing.T) {
	hw := &hijackWriter{ResponseWriter: httptest.NewRecorder()}
	h := Middleware(WithTotalMetric("total"))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Fatal(err)
		}
		conn.Close()
	}))
	h.ServeHTTP(hw, httptest.NewRequest("GET", "/", nil))
	hw.conn.Close()
}

func TestTrailersKeepOtherAnnouncements(t *testing.T) {
	h := Middleware(WithTrailers(true))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Trailer", "X-Sum")
		w.Header().Set("Server-Timing", "up;dur=1")
		Record(r.Context(), "db", time.Millisecond)
	}))
	resp, _ := get(t, h)
	if _, ok := resp.Trailer["X-Sum"]; !ok {
		t.Errorf("X-Sum trailer announcement lost: %v", resp.Trailer)
	}
	if got := resp.Header.Values("Server-Timing"); len(got) != 2 || got[0] != "up;dur=1" || got[1] != "db;dur=1" {
		t.Errorf("Server-Timing = %q", got)
	}
	if _, ok := resp.Trailer["Server-Timing"]; ok {
		t.Errorf("Server-Timing duplicated as trailer: %v", resp.Trailer)
	}
	removeTrailerAnnouncement(http.Header{}, "Server-Timing")
}

func TestTrailersHTTP2(t *testing.T) {
	h := Middleware(WithTrailers(true))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "a")
		w.(http.Flusher).Flush()
		Record(r.Context(), "late", time.Millisecond)
	}))
	srv := httptest.NewUnstartedServer(h)
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()
	resp, err := srv.Client().Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.ProtoMajor != 2 {
		t.Skipf("not http2: %s", resp.Proto)
	}
	if got := resp.Trailer.Get("Server-Timing"); got != "late;dur=1" {
		t.Errorf("trailer = %q", got)
	}
}
