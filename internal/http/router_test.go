package http_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"cypress/internal/http"
)

func TestHealth(t *testing.T) {
	router := cypresshttp.NewRouter()

	request := httptest.NewRequest(http.MethodGet, "/health", nil)
	response := httptest.NewRecorder()

	router.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf(
			"expected status %d, got %d",
			http.StatusOK,
			response.Code,
		)
	}

	expected := `{"status":"ok"}` + "\n"

	if response.Body.String() != expected {
		t.Fatalf(
			"expected body %q, got %q",
			expected,
			response.Body.String(),
		)
	}
}
