package main

import (
	"errors"
	"net/http"
	"os"
	"strings"
	"time"
)

func healthHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

func startHealthServer() (*http.Server, <-chan error) {
	port := strings.TrimSpace(os.Getenv("PORT"))
	if port == "" {
		return nil, nil
	}

	server := &http.Server{
		Addr:              ":" + port,
		Handler:           healthHandler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	errorsCh := make(chan error, 1)
	go func() {
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errorsCh <- err
		}
	}()
	return server, errorsCh
}
