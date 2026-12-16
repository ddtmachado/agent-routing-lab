package orchestrator

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ddtmachado/agent-routing-lab/internal/config"
)

func TestRESTMediaAndConcurrencyBounds(t *testing.T) {
	c, err := config.Load(filepath.Join("..", "..", "configs", "offline.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	c.Server.MaxInFlight = 1
	s := New(c, nil, nil)
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(`{"message":"x"}`))
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)

	if w.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("status=%d", w.Code)
	}

	s.slots <- struct{}{}

	r = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(`{"message":"x"}`))
	r.Header.Set("Content-Type", "application/json")

	w = httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	<-s.slots

	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "overloaded") {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}
