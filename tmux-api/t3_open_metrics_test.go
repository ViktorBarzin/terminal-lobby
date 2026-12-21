package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"terminal-lobby/telemetry"
)

func TestT3OpenFailures(t *testing.T) {
	t.Run("observe.t3-open-failures: t3.open_failed counts tl_t3_open_failures_total{cause,user}; an unknown cause counts as error and an unknown event is still dropped", func(t *testing.T) {
		m := telemetry.NewMetrics()
		for _, cause := range []any{"timeout", "error", "timeout", "nope\"} 9\nforged", nil, 3.0} {
			attrs := telemetry.Attrs{}
			if cause != nil {
				attrs["tl.cause"] = cause
			}
			recordT3OpenFailure(m, "emo", attrs)
		}
		recordT3OpenFailure(m, "", telemetry.Attrs{"tl.cause": "timeout"})
		got := renderMetrics(m)
		for _, w := range []string{
			`tl_t3_open_failures_total{cause="timeout",user="emo"} 2`,
			`tl_t3_open_failures_total{cause="error",user="emo"} 4`,
		} {
			if !strings.Contains(got, w) {
				t.Errorf("missing %q in:\n%s", w, got)
			}
		}
		if n := strings.Count(got, "tl_t3_open_failures_total{"); n != 2 {
			t.Fatalf("%d series, want 2:\n%s", n, got)
		}
		if !telemetry.IsKnown("t3.open_failed") {
			t.Fatal("t3.open_failed is not in the event catalog, so the intake drops it")
		}
	})

	t.Run("observe.t3-open-failures: the intake counts a t3.open_failed it accepts", func(t *testing.T) {
		me, _ := twoLocalUsers(t)
		withUserMap(t, "wiz="+me)
		withTelemetry(t)
		old := metrics
		metrics = telemetry.NewMetrics()
		t.Cleanup(func() { metrics = old })

		body := `{"client":"lobby-v2","events":[
			{"name":"t3.open_failed","attrs":{"tl.cause":"timeout"}},
			{"name":"t3.open_failed_typo","attrs":{"tl.cause":"timeout"}}]}`
		w := httptest.NewRecorder()
		handleTelemetry(w, telemetryReq(t, body, "wiz"))
		if w.Code != http.StatusNoContent {
			t.Fatalf("POST /telemetry: %d %q", w.Code, w.Body)
		}
		got := renderMetrics(metrics)
		if !strings.Contains(got, `tl_t3_open_failures_total{cause="timeout",user="`+me+`"} 1`) || strings.Count(got, "tl_t3_open_failures_total{") != 1 {
			t.Fatalf("want one timeout counted:\n%s", got)
		}
	})
}
