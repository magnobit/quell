package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRH2LocalAuthentication(t *testing.T) {
	for _, auth := range []string{"", "Bearer wrong", "Basic dGVzdA=="} {
		called := false
		h, e := secureLocalHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true }), nil, strings.Repeat("t", 32))
		if e != nil {
			t.Fatal(e)
		}
		r := httptest.NewRequest("GET", "http://127.0.0.1:8081/health", nil)
		r.Header.Set("Authorization", auth)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 401 || called || strings.Contains(w.Body.String(), strings.Repeat("t", 32)) {
			t.Fatalf("authentication failed: %d", w.Code)
		}
	}
	for _, token := range []string{"", "short", strings.Repeat("t", 32) + "\n"} {
		if _, e := serviceToken(token); token != "" && e == nil {
			t.Fatal("invalid token accepted")
		}
	}
	a, e := serviceToken("")
	if e != nil {
		t.Fatal(e)
	}
	b, e := serviceToken("")
	if e != nil || a == b || !validLocalToken(a) {
		t.Fatal("invalid random token")
	}
}

func TestRH2BrowserBoundary(t *testing.T) {
	for _, tc := range []struct {
		host, origin, media string
		want                int
	}{
		{"127.0.0.1:8081", "http://127.0.0.1:5176", "application/json", 200},
		{"localhost:8081", "", "application/json", 200},
		{"attacker.test:8081", "", "application/json", 403},
		{"127.0.0.1:8081", "https://attacker.test", "application/json", 403},
		{"127.0.0.1:8081", "http://localhost:9999", "application/json", 403},
		{"127.0.0.1:8081", "null", "application/json", 403},
		{"127.0.0.1:8081", "", "text/plain", 415},
	} {
		calls := 0
		h, e := secureLocalHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.Header().Set("Access-Control-Allow-Origin", "*")
			w.Write([]byte("ok"))
		}), configuredOrigins(""), strings.Repeat("t", 32))
		if e != nil {
			t.Fatal(e)
		}
		r := httptest.NewRequest("POST", "http://"+tc.host+"/compile", strings.NewReader("{}"))
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("Content-Type", tc.media)
		r.Header.Set("Authorization", "Bearer "+strings.Repeat("t", 32))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want || tc.want != 200 && calls != 0 {
			t.Fatalf("%+v got %d calls %d", tc, w.Code, calls)
		}
		if w.Header().Get("Access-Control-Allow-Origin") == "*" {
			t.Fatal("wildcard leaked")
		}
	}
	for _, origin := range []string{"*", "null", "http://localhost:5176/path", "http://user@localhost:5176", "http://localhost:5176?x"} {
		if _, e := secureLocalHandler(http.NotFoundHandler(), []string{origin}, strings.Repeat("t", 32)); e == nil {
			t.Fatal(origin)
		}
	}
}

func TestRH2ServerLimits(t *testing.T) {
	s, e := localHTTPServer("8081", http.NotFoundHandler())
	if e != nil || s.Addr != "127.0.0.1:8081" || s.ReadHeaderTimeout == 0 || s.ReadTimeout == 0 || s.WriteTimeout == 0 || s.IdleTimeout == 0 || s.MaxHeaderBytes > 32<<10 {
		t.Fatalf("unsafe server: %+v %v", s, e)
	}
	for _, port := range []string{"0", "-1", "65536", "0.0.0.0:8081"} {
		if _, e := localHTTPServer(port, nil); e == nil {
			t.Fatal(port)
		}
	}
	h, _ := secureLocalHandler(http.NotFoundHandler(), nil, strings.Repeat("t", 32))
	r := httptest.NewRequest("POST", "http://127.0.0.1/compile", nil)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+strings.Repeat("t", 32))
	r.ContentLength = 33 << 20
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 413 {
		t.Fatal(w.Code)
	}
	r = httptest.NewRequest("GET", "http://127.0.0.1/health", nil)
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
}

func TestRH2ExecutionCapacity(t *testing.T) {
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	done := make(chan struct{}, 2)
	h, _ := secureLocalHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { entered <- struct{}{}; <-release }), nil, strings.Repeat("t", 32))
	for range 2 {
		go func() {
			r := httptest.NewRequest("GET", "http://127.0.0.1/health", nil)
			r.Header.Set("Authorization", "Bearer "+strings.Repeat("t", 32))
			h.ServeHTTP(httptest.NewRecorder(), r)
			done <- struct{}{}
		}()
	}
	<-entered
	<-entered
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "http://127.0.0.1/health", nil)
	r.Header.Set("Authorization", "Bearer "+strings.Repeat("t", 32))
	h.ServeHTTP(w, r)
	close(release)
	<-done
	<-done
	if w.Code != 503 {
		t.Fatal(w.Code)
	}
}

func TestRH2ArtifactCannotEscape(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "private.json")
	os.WriteFile(outside, []byte("private"), 0600)
	if _, e := readLocalArtifact(dir, "../private.json"); e == nil {
		t.Fatal("traversal accepted")
	}
	if e := os.Symlink(outside, filepath.Join(dir, "latest.json")); e != nil {
		t.Skipf("symlink unavailable: %v", e)
	}
	if _, e := readLocalArtifact(dir, "latest.json"); e == nil {
		t.Fatal("outside symlink read")
	}
}

func TestRH2CompileStrictJSON(t *testing.T) {
	for _, body := range []string{`{"code":"H 0"} {}`, `{"code":"H 0","unexpected":true}`} {
		w := httptest.NewRecorder()
		serveMux(t.TempDir()).ServeHTTP(w, httptest.NewRequest("POST", "/compile", strings.NewReader(body)))
		if w.Code != 400 {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
	}
}
