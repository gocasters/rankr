package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gocasters/rankr/pkg/httpserver"
)

func TestWebFont(t *testing.T) {
	const path = "/assets/vazirmatn-33.003.woff2"
	server, err := newServer(httpserver.Config{Port: 8085})
	if err != nil {
		t.Fatal(err)
	}
	router := server.GetRouter()
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "font/woff2" ||
		!bytes.HasPrefix(response.Body.Bytes(), []byte("wOF2")) {
		t.Fatalf("expected a public WOFF2 font, got %d %s", response.Code, response.Header().Get("Content-Type"))
	}
	if got := response.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Errorf("unexpected font caching policy %q", got)
	}
	license := httptest.NewRecorder()
	router.ServeHTTP(license, httptest.NewRequest(http.MethodGet, "/assets/vazirmatn-OFL.txt", nil))
	if license.Code != http.StatusOK || !bytes.Contains(license.Body.Bytes(), []byte("SIL OPEN FONT LICENSE")) {
		t.Error("embedded font license is unavailable")
	}
	var page bytes.Buffer
	if err := renderLeaderboard(&page, leaderboardView{Preview: true}); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{
		`rel="preload" href="` + path + `" as="font"`,
		"@font-face", `src: url("` + path + `")`, "font-display: swap",
		"font-family: Vazirmatn, Tahoma, sans-serif",
	} {
		if !bytes.Contains(page.Bytes(), []byte(expected)) {
			t.Errorf("missing font declaration %q", expected)
		}
	}
}

func TestHealthCheck(t *testing.T) {
	server, err := newServer(httpserver.Config{
		Port: 8085,
	})
	if err != nil {
		t.Fatalf("create server: %v", err)
	}

	request := httptest.NewRequest(
		http.MethodGet, "/v1/health-check", nil,
	)
	response := httptest.NewRecorder()

	server.GetRouter().ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("want status 200, got %d", response.Code)
	}
	var body map[string]string
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatalf("decode health response: %v", err)
	}
	if body["status"] != "ok" {
		t.Fatalf("expected status field ok, got %q", body["status"])
	}

}

func TestServeStopsWhenContextCanceled(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("create listener: %v", err)
	}
	defer listener.Close()

	server, err := newServer(httpserver.Config{
		Host: "127.0.0.1",
		Port: listener.Addr().(*net.TCPAddr).Port,
	})
	if err != nil {
		t.Fatalf("create server: %v", err)
	}

	server.GetRouter().Listener = listener
	defer server.GetRouter().Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, server)
	}()

	client := &http.Client{Timeout: 2 * time.Second}
	response, err := client.Get(
		"http://" + listener.Addr().String() + "/v1/health-check",
	)
	if err != nil {
		t.Fatalf("server did not respond before cancellation: %v", err)
	}
	response.Body.Close()

	if response.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", response.StatusCode)
	}

	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("expected clean shutdown, got: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("server did not stop after cancellation")
	}
}
