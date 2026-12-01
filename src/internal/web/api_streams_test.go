package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sangehq/authama/src/internal/services/apitokens"
)

// A token may hold only apiStreamLimit event streams open at once (audit P-05):
// each stream polls the feed every tick for as long as it lives, so one leaked
// or hostile token could otherwise open them without bound. Another token is
// unaffected, and a stream that ends gives its place back.
func TestATokenHoldsOnlyALimitedNumberOfEventStreams(t *testing.T) {
	s, p := apiServerFor(t, true)
	secret, _, err := apitokens.Create(p, "ci", 0, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < apiStreamLimit; i++ {
		if !s.streams.acquire("ci") {
			t.Fatalf("stream %d of %d refused", i+1, apiStreamLimit)
		}
	}
	rec := apiGet(s, "/api/v1/events/stream", secret)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("stream %d for one token = %d, want 429", apiStreamLimit+1, rec.Code)
	}
	if !s.streams.acquire("other") {
		t.Error("another token's stream was refused")
	}
	s.streams.release("ci")
	if !s.streams.acquire("ci") {
		t.Error("a released place was not given back")
	}
}

// A stream is let in once, but it lives for as long as the client keeps it:
// revoking a token (review F1) must also end the streams it already holds
// open, rather than leave them receiving every event.
func TestRevokingATokenEndsItsOpenStream(t *testing.T) {
	s, p := apiServerFor(t, true)
	secret, _, err := apitokens.Create(p, "ci", 0, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	old := StreamEvery
	StreamEvery = 10 * time.Millisecond
	t.Cleanup(func() { StreamEvery = old })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- apiGet(s, "/api/v1/events/stream", secret, func(r *http.Request) { *r = *r.WithContext(ctx) })
	}()
	time.Sleep(50 * time.Millisecond)
	if err := apitokens.Revoke(p, "ci"); err != nil {
		t.Fatal(err)
	}
	rec := <-done
	if ctx.Err() != nil {
		t.Fatal("the stream outlived its revoked token until the client gave up")
	}
	if !strings.Contains(rec.Body.String(), "event: token_invalid") {
		t.Errorf("the stream ended without saying why:\n%s", rec.Body.String())
	}
}
