package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nreymundo/moneyrows/internal/httpapi"
)

func TestServeGracefulShutdown(t *testing.T) {
	dist := fstest.MapFS{
		"dist/index.html": {Data: []byte("<!doctype html><title>Moneyrows</title>")},
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, listener, httpapi.NewHandler(dist))
	}()

	client := &http.Client{
		Timeout:   5 * time.Second,
		Transport: &http.Transport{},
	}
	response, err := client.Get("http://" + listener.Addr().String() + "/")
	if err != nil {
		cancel()
		t.Fatalf("GET serving listener: %v", err)
	}
	body, readErr := io.ReadAll(response.Body)
	response.Body.Close()
	if readErr != nil {
		cancel()
		t.Fatalf("read response: %v", readErr)
	}
	if response.StatusCode != http.StatusOK || !strings.Contains(string(body), "Moneyrows") {
		cancel()
		t.Fatalf("unexpected response: status=%d body=%q", response.StatusCode, body)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("graceful shutdown returned an error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not stop after cancellation")
	}
}
