package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

func readLocalArtifact(directory, name string) ([]byte, error) {
	root, err := openArtifactRoot(directory)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 16<<20 {
		return nil, fmt.Errorf("artifact is not a bounded regular file")
	}
	raw, err := io.ReadAll(io.LimitReader(f, (16<<20)+1))
	if len(raw) > 16<<20 {
		return nil, fmt.Errorf("artifact exceeds 16 MiB")
	}
	return raw, err
}

// This is a trusted-user local service, not a sandbox for hostile native users.
// Browser access requires an exact operator-selected origin, never wildcard CORS.
func localOrigin(origin string) bool {
	u, err := url.Parse(origin)
	return err == nil && u.User == nil && u.Path == "" && u.RawQuery == "" && u.Fragment == "" &&
		(u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && loopbackHost(u.Host)
}

func loopbackHost(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return host == "localhost" || host == "127.0.0.1" || host == "[::1]" || host == "::1"
}

type originWriter struct {
	http.ResponseWriter
	origin string
	wrote  bool
}

func (w *originWriter) WriteHeader(status int) {
	if w.wrote {
		return
	}
	w.wrote = true
	w.Header().Del("Access-Control-Allow-Origin")
	if w.origin != "" {
		w.Header().Set("Access-Control-Allow-Origin", w.origin)
	}
	w.Header().Set("Vary", "Origin")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.ResponseWriter.WriteHeader(status)
}
func (w *originWriter) Write(b []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(b)
}

func secureLocalHandler(next http.Handler, origins []string, token string) (http.Handler, error) {
	if !validLocalToken(token) {
		return nil, fmt.Errorf("local token must be 32..256 URL-safe characters")
	}
	allowed := map[string]bool{}
	for _, o := range origins {
		if !localOrigin(o) {
			return nil, fmt.Errorf("invalid allowed origin %q: use an exact http(s) origin without a path", o)
		}
		allowed[o] = true
	}
	active := make(chan struct{}, 2)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !loopbackHost(r.Host) {
			securityHTTPError(w, "local service requires a loopback Host", http.StatusForbidden)
			return
		}
		origin := r.Header.Get("Origin")
		if origin != "" && !allowed[origin] && origin != "http://"+r.Host {
			securityHTTPError(w, "browser origin is not authorized", http.StatusForbidden)
			return
		}
		if origin == "" && r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			securityHTTPError(w, "cross-site request denied", http.StatusForbidden)
			return
		}
		out := &originWriter{ResponseWriter: w, origin: origin}
		if r.Method == http.MethodOptions {
			out.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			out.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
			out.WriteHeader(http.StatusNoContent)
			return
		}
		supplied := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") || subtle.ConstantTimeCompare([]byte(supplied), []byte(token)) != 1 {
			out.Header().Set("Content-Type", "application/json")
			out.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(out).Encode(map[string]string{"error": "Local Quell authorization required; use the token printed by quell serve", "code": "LOCAL_AUTH_REQUIRED"})
			return
		}
		if r.Method == http.MethodPost {
			media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil || media != "application/json" {
				securityHTTPError(out, "application/json required", http.StatusUnsupportedMediaType)
				return
			}
			if r.ContentLength > 32<<20 {
				securityHTTPError(out, "request exceeds 32 MiB", http.StatusRequestEntityTooLarge)
				return
			}
			r.Body = http.MaxBytesReader(out, r.Body, 32<<20)
		}
		select {
		case active <- struct{}{}:
			defer func() { <-active }()
		default:
			securityHTTPError(out, "local execution capacity reached", http.StatusServiceUnavailable)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		next.ServeHTTP(out, r.WithContext(ctx))
	}), nil
}

func localHTTPServer(port string, handler http.Handler) (*http.Server, error) {
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return nil, fmt.Errorf("port must be 1..65535")
	}
	return &http.Server{Addr: net.JoinHostPort("127.0.0.1", port), Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 3 * time.Minute, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 32 << 10}, nil
}

func configuredOrigins(value string) []string {
	if strings.TrimSpace(value) == "" {
		return []string{"http://127.0.0.1:5176", "http://localhost:5176"}
	}
	var result []string
	for _, v := range strings.Split(value, ",") {
		result = append(result, strings.TrimSpace(v))
	}
	return result
}

func validLocalToken(token string) bool {
	if len(token) < 32 || len(token) > 256 {
		return false
	}
	for _, c := range token {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}
func serviceToken(configured string) (string, error) {
	if configured != "" {
		if !validLocalToken(configured) {
			return "", fmt.Errorf("QUELL_LOCAL_TOKEN must be 32..256 URL-safe characters")
		}
		return configured, nil
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

func securityHTTPError(w http.ResponseWriter, message string, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": message})
}

func openArtifactRoot(directory string) (*os.Root, error) {
	if filepath.IsAbs(directory) {
		return os.OpenRoot(directory)
	}
	workspace, err := os.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	defer workspace.Close()
	return workspace.OpenRoot(directory)
}
func localArtifactHistory(directory string) ([]string, error) {
	root, err := openArtifactRoot(directory)
	if os.IsNotExist(err) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	folder, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer folder.Close()
	entries, err := folder.ReadDir(1025)
	if err != nil && err != io.EOF {
		return nil, err
	}
	if len(entries) > 1024 {
		return nil, fmt.Errorf("artifact history directory exceeds 1024 entries")
	}
	names := []string{}
	for _, entry := range entries {
		if entry.Type().IsRegular() {
			if _, err := time.Parse("20060102T150405.000000000Z.json", entry.Name()); err == nil {
				names = append(names, entry.Name())
			}
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	if len(names) > 12 {
		names = names[:12]
	}
	return names, nil
}
