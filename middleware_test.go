package servertiming

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func serve(h http.Handler, req *http.Request) *httptest.ResponseRecorder {
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestMiddlewareImplicit200AndExplicit(t *testing.T) {
	h := Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Record(r.Context(), "db", 5*time.Millisecond)
		fmt.Fprint(w, "hello")
	}))
	rr := serve(h, httptest.NewRequest("GET", "/", nil))
	if rr.Code != 200 || rr.Body.String() != "hello" {
		t.Fatalf("code %d body %q", rr.Code, rr.Body.String())
	}
	if got := rr.Header().Get("Server-Timing"); got != "db;dur=5" {
		t.Errorf("Server-Timing = %q", got)
	}

	h = Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		// Recorded after headers are sent: dropped without trailers.
		Record(r.Context(), "late", time.Millisecond)
	}))
	rr = serve(h, httptest.NewRequest("GET", "/", nil))
	if rr.Code != 201 {
		t.Errorf("code %d", rr.Code)
	}
	if got := rr.Header().Get("Server-Timing"); got != "" {
		t.Errorf("late metrics should not be in header, got %q", got)
	}
}

func TestMiddlewareMetricBeforeExplicitHeader(t *testing.T) {
	h := Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Record(r.Context(), "db", 5*time.Millisecond)
		w.WriteHeader(http.StatusNotFound)
	}))
	rr := serve(h, httptest.NewRequest("GET", "/", nil))
	if rr.Code != 404 {
		t.Errorf("code %d", rr.Code)
	}
	if got := rr.Header().Values("Server-Timing"); len(got) != 1 || got[0] != "db;dur=5" {
		t.Errorf("Server-Timing = %q", got)
	}
}

func TestMiddlewareEmptyBody(t *testing.T) {
	h := Middleware(WithTotalMetric("total"))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		MarkContext(r.Context(), "cache", "HIT")
	}))
	srv := httptest.NewServer(h)
	defer srv.Close()
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got := resp.Header.Get("Server-Timing")
	if !strings.HasPrefix(got, "cache;desc=HIT, total;dur=") {
		t.Errorf("Server-Timing = %q", got)
	}
}

func TestMiddlewareExistingHeaderAppended(t *testing.T) {
	h := Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Server-Timing", "upstream;dur=1")
		Record(r.Context(), "db", 2*time.Millisecond)
	}))
	rr := serve(h, httptest.NewRequest("GET", "/", nil))
	got := rr.Header().Values("Server-Timing")
	if len(got) != 2 || got[0] != "upstream;dur=1" || got[1] != "db;dur=2" {
		t.Errorf("Server-Timing = %q", got)
	}
	ms, err := ParseHeader(rr.Header())
	if err != nil || len(ms) != 2 {
		t.Errorf("parsed %v %v", ms, err)
	}
}

func TestMiddlewareNoMetricsNoHeader(t *testing.T) {
	h := Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := FromContext(r.Context()); !ok {
			t.Error("recorder missing from context")
		}
	}))
	rr := serve(h, httptest.NewRequest("GET", "/", nil))
	if _, ok := rr.Header()["Server-Timing"]; ok {
		t.Error("unexpected Server-Timing header")
	}
}

func TestMiddlewareTimingAllowOrigin(t *testing.T) {
	h := Middleware(WithTimingAllowOrigin("https://a.example", "https://b.example"), nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	rr := serve(h, httptest.NewRequest("GET", "/", nil))
	if got := rr.Header().Get("Timing-Allow-Origin"); got != "https://a.example, https://b.example" {
		t.Errorf("TAO = %q", got)
	}
	h = Middleware(WithTimingAllowOrigin("*"))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(204)
	}))
	rr = serve(h, httptest.NewRequest("GET", "/", nil))
	if got := rr.Header().Get("Timing-Allow-Origin"); got != "*" {
		t.Errorf("TAO = %q", got)
	}
	h = Middleware(WithTimingAllowOrigin(" ", "\n"))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	rr = serve(h, httptest.NewRequest("GET", "/", nil))
	if _, ok := rr.Header()["Timing-Allow-Origin"]; ok {
		t.Error("unexpected TAO")
	}
}

func TestMiddlewareAllowFunc(t *testing.T) {
	var collected int
	h := Middleware(
		WithAllowFunc(func(r *http.Request) bool { return r.Header.Get("X-Debug") == "1" }),
		WithTimingAllowOrigin("*"),
		WithTotalMetric("total"),
	)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec, _ := FromContext(r.Context())
		rec.Mark("cache", "HIT")
		collected = len(rec.Metrics())
		fmt.Fprint(w, "ok")
	}))

	rr := serve(h, httptest.NewRequest("GET", "/", nil))
	if _, ok := rr.Header()["Server-Timing"]; ok {
		t.Error("Server-Timing emitted although not allowed")
	}
	if _, ok := rr.Header()["Timing-Allow-Origin"]; ok {
		t.Error("TAO emitted although not allowed")
	}
	if collected != 1 {
		t.Errorf("metrics should still be collected, got %d", collected)
	}

	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("X-Debug", "1")
	rr = serve(h, req)
	if got := rr.Header().Get("Server-Timing"); !strings.HasPrefix(got, "cache;desc=HIT, total;dur=") {
		t.Errorf("Server-Timing = %q", got)
	}
	if rr.Header().Get("Timing-Allow-Origin") != "*" {
		t.Error("TAO missing")
	}
}

func TestMiddlewareMaxMetricsAndInvalidTotal(t *testing.T) {
	h := Middleware(WithMaxMetrics(2), WithTotalMetric("bad name"))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, n := range []string{"a", "b", "c"} {
			MarkContext(r.Context(), n)
		}
	}))
	rr := serve(h, httptest.NewRequest("GET", "/", nil))
	if got := rr.Header().Get("Server-Timing"); got != "a, b" {
		t.Errorf("Server-Timing = %q", got)
	}
}

func TestMiddlewareInformational(t *testing.T) {
	h := Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusEarlyHints)
		Record(r.Context(), "db", time.Millisecond)
		fmt.Fprint(w, "ok")
	}))
	rr := serve(h, httptest.NewRequest("GET", "/", nil))
	if got := rr.Header().Get("Server-Timing"); got != "db;dur=1" {
		t.Errorf("Server-Timing = %q", got)
	}
}

func TestMiddlewareTrailers(t *testing.T) {
	h := Middleware(WithTrailers(true), WithTotalMetric("total"))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Record(r.Context(), "early", time.Millisecond)
		fmt.Fprint(w, "chunk1")
		w.(http.Flusher).Flush()
		Record(r.Context(), "stream", 2*time.Millisecond, "chunk work")
		fmt.Fprint(w, "chunk2")
	}))
	srv := httptest.NewServer(h)
	defer srv.Close()
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "chunk1chunk2" {
		t.Errorf("body %q", body)
	}
	if got := resp.Header.Get("Server-Timing"); got != "early;dur=1" {
		t.Errorf("header Server-Timing = %q", got)
	}
	tr := strings.Join(resp.Trailer.Values("Server-Timing"), ", ")
	if !strings.HasPrefix(tr, "stream;dur=2;desc=\"chunk work\", total;dur=") {
		t.Errorf("trailer Server-Timing = %q (all trailers %v)", tr, resp.Trailer)
	}
}

func TestMiddlewareTrailersAllBeforeHeaders(t *testing.T) {
	h := Middleware(WithTrailers(true))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Record(r.Context(), "db", time.Millisecond)
	}))
	srv := httptest.NewServer(h)
	defer srv.Close()
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if got := resp.Header.Get("Server-Timing"); got != "db;dur=1" {
		t.Errorf("header = %q", got)
	}
	if len(resp.Trailer) != 0 {
		t.Errorf("unexpected trailers %v", resp.Trailer)
	}
}

func TestMiddlewareTrailersDisabledAndNotAllowed(t *testing.T) {
	h := Middleware(WithTrailers(false))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	rr := serve(h, httptest.NewRequest("GET", "/", nil))
	if rr.Header().Get("Trailer") != "" {
		t.Error("Trailer announced while disabled")
	}
	h = Middleware(WithTrailers(true), WithAllowFunc(func(*http.Request) bool { return false }))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "x")
		Record(r.Context(), "late", time.Millisecond)
	}))
	rr = serve(h, httptest.NewRequest("GET", "/", nil))
	if rr.Header().Get("Trailer") != "" || rr.Header().Get(http.TrailerPrefix+"Server-Timing") != "" {
		t.Errorf("trailers emitted although not allowed: %v", rr.Header())
	}
	hdr := http.Header{"Trailer": []string{"X-A, server-timing"}}
	announceTrailer(hdr, "Server-Timing")
	if len(hdr.Values("Trailer")) != 1 {
		t.Errorf("duplicate trailer announcement: %v", hdr)
	}
	hdr = http.Header{}
	announceTrailer(hdr, "Server-Timing")
	if hdr.Get("Trailer") != "Server-Timing" {
		t.Errorf("trailer announcement: %v", hdr)
	}
}

func TestMiddlewareResponseController(t *testing.T) {
	h := Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Record(r.Context(), "db", time.Millisecond)
		rc := http.NewResponseController(w)
		fmt.Fprint(w, "a")
		if err := rc.Flush(); err != nil {
			t.Errorf("flush: %v", err)
		}
		if err := rc.SetWriteDeadline(time.Now().Add(time.Second)); err != nil {
			t.Errorf("deadline: %v", err)
		}
		Record(r.Context(), "late", time.Millisecond)
		fmt.Fprint(w, "b")
	}))
	srv := httptest.NewServer(h)
	defer srv.Close()
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "ab" || resp.Header.Get("Server-Timing") != "db;dur=1" {
		t.Errorf("body %q header %q", body, resp.Header.Get("Server-Timing"))
	}
}

type plainWriter struct{ http.ResponseWriter }

func TestMiddlewareFlushWithoutFlusher(t *testing.T) {
	rr := httptest.NewRecorder()
	h := Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.(http.Flusher).Flush()
		fmt.Fprint(w, "x")
	}))
	h.ServeHTTP(plainWriter{rr}, httptest.NewRequest("GET", "/", nil))
	if rr.Body.String() != "x" {
		t.Errorf("body %q", rr.Body.String())
	}
}

type hijackWriter struct {
	http.ResponseWriter
	conn net.Conn
}

func (h *hijackWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	c1, c2 := net.Pipe()
	h.conn = c2
	return c1, bufio.NewReadWriter(bufio.NewReader(c1), bufio.NewWriter(c1)), nil
}

func TestMiddlewareHijack(t *testing.T) {
	hw := &hijackWriter{ResponseWriter: httptest.NewRecorder()}
	h := Middleware(WithTotalMetric("total"))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Fatal("wrapper should implement Hijacker")
		}
		conn, _, err := hj.Hijack()
		if err != nil {
			t.Fatal(err)
		}
		conn.Close()
	}))
	h.ServeHTTP(hw, httptest.NewRequest("GET", "/", nil))
	hw.conn.Close()
	if _, ok := hw.Header()["Server-Timing"]; ok {
		t.Error("no timing header after hijack")
	}

	rr := httptest.NewRecorder()
	h = Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, _, err := w.(http.Hijacker).Hijack(); err == nil {
			t.Error("expected hijack error")
		}
		fmt.Fprint(w, "ok")
	}))
	h.ServeHTTP(rr, httptest.NewRequest("GET", "/", nil))
	if rr.Body.String() != "ok" {
		t.Errorf("body %q", rr.Body.String())
	}
}

func TestMiddlewareConcurrentRequests(t *testing.T) {
	h := Middleware(WithTotalMetric("total"))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var wg sync.WaitGroup
		for i := 0; i < 5; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				Record(r.Context(), fmt.Sprintf("m%d", i), time.Millisecond)
			}(i)
		}
		wg.Wait()
	}))
	srv := httptest.NewServer(h)
	defer srv.Close()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := http.Get(srv.URL)
			if err != nil {
				t.Error(err)
				return
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			ms, err := ParseHeader(resp.Header)
			if err != nil || len(ms) != 6 {
				t.Errorf("metrics %d err %v", len(ms), err)
			}
		}()
	}
	wg.Wait()
}

func TestMiddlewarePanicStillFinishes(t *testing.T) {
	h := Middleware(WithTotalMetric("total"))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("boom")
	}))
	rr := httptest.NewRecorder()
	func() {
		defer func() {
			if recover() == nil {
				t.Error("panic not propagated")
			}
		}()
		h.ServeHTTP(rr, httptest.NewRequest("GET", "/", nil))
	}()
	if !strings.HasPrefix(rr.Header().Get("Server-Timing"), "total;dur=") {
		t.Errorf("header %q", rr.Header().Get("Server-Timing"))
	}
}
