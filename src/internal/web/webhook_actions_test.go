package web

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/sangehq/authama/src/internal/util/envnames"
)

// The Integrations page's Test and Deliver buttons reach the endpoint: Test
// sends one signed request and reports the answer, and Deliver reports "No
// webhook is on" until one is on (audit 2026-12-07 F-020: neither action had
// a handler test).
func TestTheWebhookTestAndDeliverActionsReachTheEndpoint(t *testing.T) {
	t.Setenv(envnames.WebhooksAllowPrivate, "true") // the endpoint is on this machine
	var hits atomic.Int32
	var signed atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		signed.Store(r.Header.Get("webhook-signature") != "")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	s, _, _ := newTestServer(t)
	c := signIn(t, s)
	if rec := c.change("/webhooks/add", url.Values{"name": {"ops"}, "url": {srv.URL + "/hook"}}); rec.Code != http.StatusOK {
		t.Fatalf("add: %d\n%.1500s", rec.Code, rec.Body.String())
	}

	rec := c.change("/webhooks/test", url.Values{"name": {"ops"}})
	body := html.UnescapeString(rec.Body.String())
	if rec.Code != http.StatusOK || !strings.Contains(body, "Webhook ops answered 204.") {
		t.Fatalf("test: %d\n%.1500s", rec.Code, body)
	}
	if hits.Load() != 1 || !signed.Load() {
		t.Fatalf("the endpoint got %d requests, signed=%v; want 1 signed", hits.Load(), signed.Load())
	}
	if rec := c.change("/webhooks/test", url.Values{"name": {"nobody"}}); rec.Code == http.StatusOK && !strings.Contains(rec.Body.String(), "nobody") {
		t.Errorf("testing an unknown webhook said nothing about it: %d", rec.Code)
	}

	if rec := c.change("/webhooks/disable", url.Values{"name": {"ops"}}); rec.Code != http.StatusOK {
		t.Fatalf("disable: %d", rec.Code)
	}
	rec = c.change("/webhooks/deliver", url.Values{})
	if body := html.UnescapeString(rec.Body.String()); rec.Code != http.StatusOK || !strings.Contains(body, "No webhook is on.") {
		t.Fatalf("deliver with every webhook off: %d\n%.1500s", rec.Code, body)
	}
	if rec := c.change("/webhooks/enable", url.Values{"name": {"ops"}}); rec.Code != http.StatusOK {
		t.Fatalf("enable: %d", rec.Code)
	}
	rec = c.change("/webhooks/deliver", url.Values{})
	if body := html.UnescapeString(rec.Body.String()); rec.Code != http.StatusOK || !strings.Contains(body, "Delivered.") {
		t.Fatalf("deliver: %d\n%.1500s", rec.Code, body)
	}
}
