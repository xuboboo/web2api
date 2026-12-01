package core

import (
	"errors"
	"strings"
	"testing"
)

// A browser challenge that is masked by a successful HTTP fallback must still
// be visible to monitoring — HTTP 200 alone cannot reveal it.
func TestEngineDegradedMetric(t *testing.T) {
	m := &metricsRegistry{}
	m.IncEngineDegraded("so360", "captcha")
	m.IncEngineDegraded("so360", "captcha_gate")
	m.IncEngineDegraded("baidu", DegradedReason(ErrCaptcha))
	m.IncEngineDegraded("", "")

	rendered := m.RenderOpenMetrics()
	for _, want := range []string{
		`engine_degraded_total{engine="so360",reason="captcha"} 1`,
		`engine_degraded_total{engine="so360",reason="captcha_gate"} 1`,
		`engine_degraded_total{engine="baidu",reason="captcha"} 1`,
		`engine_degraded_total{engine="unknown",reason="unknown"} 1`,
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("missing %q in metrics output:\n%s", want, rendered)
		}
	}
	if n := strings.Count(rendered, "engine_degraded_total{"); n != 4 {
		t.Fatalf("expected 4 degraded rows, got %d:\n%s", n, rendered)
	}
}

func TestDegradedReason(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{ErrCaptcha, "captcha"},
		{ErrSearchTimeout, "timeout"},
		{ErrBlocked, "blocked"},
		{ErrParser, "parser"},
		{errors.New("misc"), "unknown"},
		{nil, "unknown"},
	}
	for _, tc := range cases {
		if got := DegradedReason(tc.err); got != tc.want {
			t.Fatalf("DegradedReason(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}
