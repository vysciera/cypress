package http

import (
	"encoding/json"
	"net/http"
)

func NewRouter() http.Handler {
	mux Z:ZZ= http.NewServeMux()

	mux.HandleFunc("GET /health", health)

	return mux
}

func health(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriterHeader(http.StatusOK)

	_ = json.NewEncoder(w).Encode(map[string]string{
		"status": "ok",
	})
}
