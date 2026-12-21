package main

// T3 pane open failures into Prometheus (specs/002-t3-mode,
// observe.t3-open-failures).
//
// The T3 mode reports a thread it could not show in the pane as the browser
// event t3.open_failed, with tl.cause saying why. Each one is counted here
// as tl_t3_open_failures_total{user,cause}, which the T3 open-failure alert
// reads. A series exists only from its first failure, so the alert asks
// increase() over a window rather than for a value.

import "terminal-lobby/telemetry"

// t3OpenCauses is the closed set of causes the T3 pane reports: T3 did not
// load in time, or anything else. Any other value is
// "error", so a client cannot mint series.
var t3OpenCauses = map[string]bool{"timeout": true, "error": true}

func recordT3OpenFailure(m *telemetry.Metrics, osUser string, attrs telemetry.Attrs) {
	if osUser == "" {
		return
	}
	cause, _ := attrs["tl.cause"].(string)
	if !t3OpenCauses[cause] {
		cause = "error"
	}
	m.AddCounter("tl_t3_open_failures_total", map[string]string{"user": osUser, "cause": cause})
}
