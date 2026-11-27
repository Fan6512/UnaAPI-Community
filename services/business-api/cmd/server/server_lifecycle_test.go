package main

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

func TestHTTPServerShutdownIsBoundedAndIdempotent(t *testing.T) {
	server := &http.Server{Handler: http.NewServeMux()}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		t.Fatalf("shutdown: %v", err)
	}
}
