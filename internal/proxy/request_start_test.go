package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"aisense/internal/config"
)

func TestRequestStartTimeoutAdaptsOnlyForLargeRequests(t *testing.T) {
	for _, tc := range []struct {
		name         string
		configured   int
		responseBase int
		requestBytes int64
		want         int
	}{
		{"small prompt", 10, 20, 32 << 10, 10},
		{"medium history", 10, 20, 500 << 10, 54},
		{"large agent history", 10, 20, 4_593_039, 120},
		{"operator chooses longer cap", 150, 20, 500 << 10, 150},
		{"disabled overall cap", 0, 20, 4_593_039, 0},
		{"legacy negative value", -1, 20, 4_593_039, 120},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := requestStartTimeoutSeconds(tc.configured, tc.responseBase, tc.requestBytes)
			if got != tc.want {
				t.Fatalf("timeout = %d seconds, want %d", got, tc.want)
			}
		})
	}
}

func TestResponseStartTimeoutReservesFailoverHeadroomForMultiUpstreamSearch(t *testing.T) {
	up1 := &config.Upstream{ID: "up1", Enabled: true, AuthMode: "none", BaseURL: "https://a.invalid", Models: []string{"m"}}
	up2 := &config.Upstream{ID: "up2", Enabled: true, AuthMode: "none", BaseURL: "https://b.invalid", Models: []string{"m"}}
	p := protocolGateway(t, up1, up2)
	if err := p.Cfg.Update(func(c *config.Config) error {
		c.Routing.ResponseStartTimeoutSeconds = 120
		c.Routing.RequestStartTimeoutSeconds = 120
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx := context.WithValue(req.Context(), requestStartDeadlineKey{}, time.Now().Add(120*time.Second))
	req = withStartRoute(req.WithContext(ctx), up1, "m")

	got, err := p.responseStartTimeout(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got >= 90*time.Second || got < 70*time.Second {
		t.Fatalf("expected failover headroom cap around 80s (2/3 of 120s), got %s", got)
	}

	// Exact model requests keep their full attempt timeout.
	exactReq := req.WithContext(context.WithValue(req.Context(), exactModelKey{}, "m"))
	gotExact, err := p.responseStartTimeout(exactReq)
	if err != nil {
		t.Fatalf("unexpected exact error: %v", err)
	}
	if gotExact != 120*time.Second {
		t.Fatalf("exact request timeout = %s, want 120s", gotExact)
	}

	// Single-upstream gateways do not reserve headroom when no fallback exists.
	single := protocolGateway(t, up1)
	if err := single.Cfg.Update(func(c *config.Config) error {
		c.Routing.ResponseStartTimeoutSeconds = 120
		c.Routing.RequestStartTimeoutSeconds = 120
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	gotSingle, err := single.responseStartTimeout(req)
	if err != nil {
		t.Fatalf("unexpected single error: %v", err)
	}
	if gotSingle != 120*time.Second {
		t.Fatalf("single-upstream timeout = %s, want 120s", gotSingle)
	}
}
