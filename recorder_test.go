package servertiming

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRecorderBasic(t *testing.T) {
	r := NewRecorder()
	r.Record("db", 5*time.Millisecond, "q")
	r.Mark("cache", "HIT")
	r.Add(NewMetric("bad name", time.Second))
	r.Add(Mark("x"))
	if got, want := r.HeaderValue(), `db;dur=5;desc=q, cache;desc=HIT, x`; got != want {
		t.Errorf("HeaderValue = %q, want %q", got, want)
	}
	ms := r.Metrics()
	ms[0].Name = "changed"
	if r.Metrics()[0].Name != "db" {
		t.Error("Metrics must return a copy")
	}

	capped := NewRecorder(WithRecorderMaxMetrics(2), nil)
	for i := 0; i < 5; i++ {
		capped.Mark("m")
	}
	if n := len(capped.Metrics()); n != 2 {
		t.Errorf("capped len = %d", n)
	}
	unl := NewRecorder(WithRecorderMaxMetrics(0))
	unl.Mark("a")
	if len(unl.Metrics()) != 1 {
		t.Error("zero max should be unlimited")
	}

	var nilRec *Recorder
	nilRec.Add(Mark("a"))
	nilRec.Record("a", 0)
	nilRec.Mark("a")
	if nilRec.Metrics() != nil || nilRec.HeaderValue() != "" {
		t.Error("nil recorder should be empty")
	}
	nilRec.Start("a").Stop()
}

func TestMeasure(t *testing.T) {
	r := NewRecorder()
	r.Measure("work", "d", func() { time.Sleep(time.Millisecond) })
	want := errors.New("boom")
	if err := r.MeasureErr("fail", "", func() error { return want }); !errors.Is(err, want) {
		t.Errorf("MeasureErr = %v", err)
	}
	ms := r.Metrics()
	if len(ms) != 2 || ms[0].Name != "work" || ms[0].Description != "d" || !ms[0].HasDuration || ms[1].Name != "fail" {
		t.Fatalf("metrics %#v", ms)
	}
	if ms[0].Duration < time.Millisecond {
		t.Errorf("duration %v", ms[0].Duration)
	}

	// Measure records even on panic.
	func() {
		defer func() { _ = recover() }()
		r.Measure("panic", "", func() { panic("x") })
	}()
	if got := r.Metrics(); len(got) != 3 || got[2].Name != "panic" {
		t.Errorf("panic metric not recorded: %#v", got)
	}
}

func TestSpan(t *testing.T) {
	r := NewRecorder()
	s := r.Start("op")
	if s.Duration() < 0 {
		t.Error("negative")
	}
	s.WithDescription("late desc")
	d1 := s.Stop()
	s.WithDescription("ignored")
	time.Sleep(time.Millisecond)
	d2 := s.Stop()
	if d1 != d2 || s.Duration() != d1 {
		t.Errorf("Stop not idempotent: %v %v %v", d1, d2, s.Duration())
	}
	ms := r.Metrics()
	if len(ms) != 1 || ms[0].Description != "late desc" || ms[0].Duration != d1 {
		t.Errorf("metrics %#v", ms)
	}

	var nilSpan *Span
	if nilSpan.Stop() != 0 || nilSpan.Duration() != 0 || nilSpan.WithDescription("x") != nil {
		t.Error("nil span should be safe")
	}
}

func TestContext(t *testing.T) {
	ctx := context.Background()
	if _, ok := FromContext(ctx); ok {
		t.Error("unexpected recorder")
	}
	if _, ok := FromContext(nilContext()); ok {
		t.Error("nil ctx")
	}
	if NewContext(ctx, nil) != ctx {
		t.Error("nil recorder should not change ctx")
	}

	// No-ops without recorder.
	Start(ctx, "a").Stop()
	Record(ctx, "a", time.Second)
	MarkContext(ctx, "a")

	r := NewRecorder()
	ctx = NewContext(ctx, r)
	if got, ok := FromContext(ctx); !ok || got != r {
		t.Fatal("FromContext")
	}
	Start(ctx, "span", "start").Stop()
	Record(ctx, "rec", 3*time.Millisecond, "d")
	MarkContext(ctx, "mk", "HIT")
	got := r.HeaderValue()
	if !strings.HasPrefix(got, "span;dur=") || !strings.HasSuffix(got, `;desc=start, rec;dur=3;desc=d, mk;desc=HIT`) {
		t.Errorf("got %q", got)
	}
	if n := len(r.Metrics()); n != 3 {
		t.Errorf("len %d", n)
	}
}

func nilContext() context.Context { return nil }

func TestRecorderConcurrent(t *testing.T) {
	r := NewRecorder()
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := r.Start("s")
			for j := 0; j < 20; j++ {
				r.Record("r", time.Millisecond)
				r.Mark("m")
				_ = r.Metrics()
				_ = r.HeaderValue()
				_ = s.Duration()
				s.WithDescription("d")
			}
			var wg2 sync.WaitGroup
			for k := 0; k < 4; k++ {
				wg2.Add(1)
				go func() { defer wg2.Done(); s.Stop() }()
			}
			wg2.Wait()
		}()
	}
	wg.Wait()
	if n := len(r.Metrics()); n != 50*41 {
		t.Errorf("got %d metrics", n)
	}
}
