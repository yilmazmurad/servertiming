package servertiming

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func upstream(header ...string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, h := range header {
			w.Header().Add("Server-Timing", h)
		}
		w.Write([]byte("ok"))
	})
}

func doReq(t *testing.T, c *http.Client, url string, ctx context.Context) *http.Response {
	t.Helper()
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

func TestTransportForward(t *testing.T) {
	srv := httptest.NewServer(upstream("db;dur=1.5", "cache;desc=HIT"))
	defer srv.Close()

	rec := NewRecorder()
	ctx := NewContext(context.Background(), rec)
	var seen []Metric
	tr := &Transport{
		ForwardToContext: true,
		Prefix:           "up_",
		RecordRoundTrip:  "rtt",
		OnMetrics:        func(req *http.Request, resp *http.Response, m []Metric) { seen = m },
	}
	doReq(t, &http.Client{Transport: tr}, srv.URL, ctx)
	ms := rec.Metrics()
	if len(ms) != 3 || ms[0].Name != "rtt" || !ms[0].HasDuration || ms[1].Name != "up_db" || ms[1].Duration != 1500*time.Microsecond || ms[2].Name != "up_cache" || ms[2].Description != "HIT" {
		t.Fatalf("metrics %#v", ms)
	}
	if len(seen) != 2 || seen[0].Name != "db" {
		t.Errorf("OnMetrics saw %#v", seen)
	}

	// No recorder in context: no panic.
	doReq(t, &http.Client{Transport: tr}, srv.URL, context.Background())
}

func TestTransportNoForwardWithoutFlag(t *testing.T) {
	srv := httptest.NewServer(upstream("db;dur=1"))
	defer srv.Close()
	rec := NewRecorder()
	ctx := NewContext(context.Background(), rec)
	called := false
	tr := &Transport{Base: nil, OnMetrics: func(*http.Request, *http.Response, []Metric) { called = true }}
	doReq(t, &http.Client{Transport: tr}, srv.URL, ctx)
	if len(rec.Metrics()) != 0 || !called {
		t.Errorf("metrics %#v called %v", rec.Metrics(), called)
	}

	// Zero transport does nothing but pass through.
	resp := doReq(t, &http.Client{Transport: &Transport{}}, srv.URL, ctx)
	if resp.Header.Get("Server-Timing") != "db;dur=1" {
		t.Error("response modified")
	}
}

func TestTransportNoHeaderAndBadHeader(t *testing.T) {
	srv := httptest.NewServer(upstream())
	defer srv.Close()
	calls := 0
	tr := &Transport{ForwardToContext: true, OnMetrics: func(_ *http.Request, _ *http.Response, m []Metric) {
		calls++
		if m != nil {
			t.Errorf("expected nil metrics, got %v", m)
		}
	}}
	rec := NewRecorder()
	doReq(t, &http.Client{Transport: tr}, srv.URL, NewContext(context.Background(), rec))
	if calls != 1 {
		t.Errorf("calls %d", calls)
	}

	bad := httptest.NewServer(upstream("\"bad"))
	defer bad.Close()
	doReq(t, &http.Client{Transport: tr}, bad.URL, NewContext(context.Background(), rec))
	if calls != 1 || len(rec.Metrics()) != 0 {
		t.Errorf("bad header: calls %d metrics %v", calls, rec.Metrics())
	}
}

func TestTransportErrors(t *testing.T) {
	boom := errors.New("boom")
	rec := NewRecorder()
	ctx := NewContext(context.Background(), rec)
	tr := &Transport{
		Base:            rtFunc(func(*http.Request) (*http.Response, error) { return nil, boom }),
		RecordRoundTrip: "rtt",
		OnMetrics:       func(*http.Request, *http.Response, []Metric) { t.Error("OnMetrics called on error") },
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://example.invalid", nil)
	if _, err := tr.RoundTrip(req); !errors.Is(err, boom) {
		t.Errorf("err %v", err)
	}
	if ms := rec.Metrics(); len(ms) != 1 || ms[0].Name != "rtt" {
		t.Errorf("metrics %#v", ms)
	}

	// nil response without error.
	tr = &Transport{Base: rtFunc(func(*http.Request) (*http.Response, error) { return nil, nil }), ForwardToContext: true}
	if resp, err := tr.RoundTrip(req); resp != nil || err != nil {
		t.Errorf("resp %v err %v", resp, err)
	}

	// Custom base is used.
	used := false
	tr = &Transport{Base: rtFunc(func(*http.Request) (*http.Response, error) {
		used = true
		return &http.Response{Header: http.Header{"Server-Timing": []string{"a;dur=1"}}}, nil
	}), ForwardToContext: true}
	rec2 := NewRecorder()
	req2, _ := http.NewRequestWithContext(NewContext(context.Background(), rec2), "GET", "http://example.invalid", nil)
	tr.RoundTrip(req2)
	if !used || rec2.HeaderValue() != "a;dur=1" {
		t.Errorf("used %v metrics %q", used, rec2.HeaderValue())
	}
}
