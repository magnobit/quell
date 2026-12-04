// Copyright 2026 Magnobit, Inc. All rights reserved.

package main

import (
	"encoding/json"
	"fmt"
	"github.com/magnobit/quell/simulate"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"runtime/debug"
	"strings"
	"time"

	"github.com/magnobit/quell/compile"
	"github.com/magnobit/quell/device"
	"github.com/magnobit/quell/internal/bench"
	"github.com/magnobit/quell/internal/check"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/optimizer"
	"github.com/magnobit/quell/internal/parser"
	"github.com/spf13/cobra"
)

const maxRequestBytes = 1 << 20 // 1 MB

func newServeCmd() *cobra.Command {
	var port string

	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Start the HTTP compile server",
		Example: `  quell serve
  quell serve --port 9000`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !cmd.Flags().Changed("port") {
				if p := os.Getenv("PORT"); p != "" {
					port = p
				}
			}
			return serve(port)
		},
	}

	cmd.Flags().StringVar(&port, "port", "8081", "port to listen on (env PORT)")
	return cmd
}

func serve(port string) error {
	token, err := serviceToken(os.Getenv("QUELL_LOCAL_TOKEN"))
	if err != nil {
		return err
	}
	handler, err := secureLocalHandler(serveMux("benchmarks/results"), configuredOrigins(os.Getenv("QUELL_ALLOWED_ORIGINS")), token)
	if err != nil {
		return err
	}
	server, err := localHTTPServer(port, handler)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", server.Addr)
	if err != nil {
		return err
	}
	defer listener.Close()
	fmt.Printf("Quell compile server v%s listening on %s (trusted local service)\n", version, server.Addr)
	if os.Getenv("QUELL_LOCAL_TOKEN") == "" {
		fmt.Printf("Local API token (keep private): %s\n", token)
	} else {
		fmt.Println("Local API token supplied via QUELL_LOCAL_TOKEN")
	}
	return server.Serve(listener)
}

func serveMux(benchDir string) *http.ServeMux {
	mux := http.NewServeMux()
	registerPortableCheck(mux, benchDir)
	registerAssurance(mux)
	registerQEC(mux)

	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{
			"status":  "ok",
			"service": "quell-compiler",
			"version": version,
		})
	})

	mux.HandleFunc("OPTIONS /compile", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("POST /compile", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Content-Type", "application/json")

		// Panic recovery — a compiler bug must not crash the server
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("compile panic: %v\n%s", rec, debug.Stack())
				w.WriteHeader(http.StatusInternalServerError)
				json.NewEncoder(w).Encode(map[string]string{
					"error": fmt.Sprintf("internal compiler error: %v", rec),
				})
			}
		}()

		r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)

		var req struct {
			Code     string   `json:"code"`
			Target   string   `json:"target"`
			Targets  []string `json:"targets"`
			Optimize *bool    `json:"optimize"` // defaults to true when omitted
		}
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&req); err != nil {
			status := http.StatusBadRequest
			msg := "invalid request body"
			if err.Error() == "http: request body too large" {
				status = http.StatusRequestEntityTooLarge
				msg = fmt.Sprintf("request body exceeds %d bytes", maxRequestBytes)
			}
			w.WriteHeader(status)
			json.NewEncoder(w).Encode(map[string]string{"error": msg})
			return
		}
		if err := decoder.Decode(&struct{}{}); err != io.EOF {
			securityHTTPError(w, "expected exactly one JSON request", 400)
			return
		}
		if len(req.Code) > simulate.MaxPreparedSource {
			securityHTTPError(w, "source exceeds 65536 bytes", 413)
			return
		}
		if req.Code == "" {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "code is required"})
			return
		}

		spec := strings.TrimSpace(req.Target)
		if len(req.Targets) > 0 {
			spec = strings.Join(req.Targets, ",")
		}
		if spec == "" {
			spec = "openqasm"
		}
		targets, terr := compile.ResolveTargets(spec)
		if terr != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": terr.Error(), "errorType": "validation"})
			return
		}

		circ, err := parser.ParseContext(r.Context(), req.Code)
		if err != nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
			json.NewEncoder(w).Encode(map[string]string{
				"error":     err.Error(),
				"errorType": "parse",
			})
			return
		}
		if err := check.Fail(circ); err != nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
			json.NewEncoder(w).Encode(map[string]string{
				"error":     err.Error(),
				"errorType": "check",
			})
			return
		}

		optimize := true
		if req.Optimize != nil {
			optimize = *req.Optimize
		}

		emitted := map[compile.Target]compile.CompileResult{}
		for _, target := range targets {
			var result compile.CompileResult
			result, err = compile.CompileWithOptionsContext(r.Context(), req.Code, target, compile.CompileOptions{Optimize: optimize})
			if err != nil {
				break
			}
			emitted[target] = result
		}
		if err != nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
			json.NewEncoder(w).Encode(map[string]string{
				"error":     err.Error(),
				"errorType": "compile",
			})
			return
		}

		if len(targets) == 1 {
			target := targets[0]
			one := emitted[target]
			lang := "python"
			if target == compile.OpenQASM || target == compile.OpenQASM2 {
				lang = "openqasm"
			}
			if target == compile.QSharp {
				lang = "qsharp"
			}
			json.NewEncoder(w).Encode(map[string]any{
				"result":         one.Code,
				"target":         string(target),
				"language":       lang,
				"optimizerNotes": one.OptimizerNotes,
				"fingerprint":    compile.Fingerprint(req.Code, string(target), optimize),
			})
			return
		}

		results := map[string]string{}
		prints := map[string]string{}
		var notes []string
		for _, target := range targets {
			one := emitted[target]
			results[string(target)] = one.Code
			prints[string(target)] = compile.Fingerprint(req.Code, string(target), optimize)
			notes = one.OptimizerNotes
		}
		json.NewEncoder(w).Encode(map[string]any{
			"results":        results,
			"fingerprints":   prints,
			"optimizerNotes": notes,
		})
	})

	cors := func(w http.ResponseWriter) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
	}
	prepareOrigin := func(w http.ResponseWriter, r *http.Request) bool {
		origin := r.Header.Get("Origin")
		if origin == "" {
			return true
		}
		u, err := url.Parse(origin)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") ||
			(u.Hostname() != "localhost" && u.Hostname() != "127.0.0.1" && u.Hostname() != "::1") {
			http.Error(w, "preparation is available to local browser origins only", http.StatusForbidden)
			return false
		}
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		w.Header().Add("Vary", "Origin")
		return true
	}
	stage2 := stage2Handler(compile.NewArtifactCache(8 << 20))
	mux.HandleFunc("POST /stage2", func(w http.ResponseWriter, r *http.Request) {
		if prepareOrigin(w, r) {
			stage2(w, r)
		}
	})
	mux.HandleFunc("OPTIONS /stage2", func(w http.ResponseWriter, r *http.Request) {
		if prepareOrigin(w, r) {
			w.WriteHeader(http.StatusNoContent)
		}
	})

	cache := simulate.NewProgramCache(8 << 20)
	mux.HandleFunc("POST /prepare", func(w http.ResponseWriter, r *http.Request) {
		if !prepareOrigin(w, r) {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
		var req struct {
			Code   string `json:"code"`
			Bypass bool   `json:"bypass_cache"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "invalid prepare request"})
			return
		}
		start := time.Now()
		program, hit, err := cache.Prepare(r.Context(), req.Code, req.Bypass)
		if err != nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"schema_version": "quell-prepared-v1", "program": program.Metadata(), "cache_hit": hit, "duration_ns": time.Since(start).Nanoseconds(), "cache": cache.Stats()})
	})

	mux.HandleFunc("OPTIONS /prepare", func(w http.ResponseWriter, r *http.Request) {
		if !prepareOrigin(w, r) {
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("OPTIONS /explain", func(w http.ResponseWriter, r *http.Request) {
		cors(w)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /explain", func(w http.ResponseWriter, r *http.Request) {
		cors(w)
		w.Header().Set("Content-Type", "application/json")
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		var req struct {
			Code    string `json:"code"`
			Device  string `json:"device"`
			Routing string `json:"routing"`
			Seed    int64  `json:"routing_seed"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Code == "" {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "code is required and must be at most 64 KiB"})
			return
		}
		circ, err := parser.Parse(req.Code)
		if err != nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		if len(circ.Instructions) > 2000 {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			json.NewEncoder(w).Encode(map[string]string{"error": "circuit exceeds the local explain limit of 2000 instructions"})
			return
		}
		prog := ir.Lower(circ)
		original := string(ir.CanonicalBytes(prog))
		if req.Routing != "" {
			routed, report, err := routedExplain(prog, req.Device, req.Routing, req.Seed)
			if err != nil {
				w.WriteHeader(http.StatusUnprocessableEntity)
				json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"report": report, "routing": report.Routing, "original_ir": original, "optimized_ir": string(ir.CanonicalBytes(routed))})
			return
		}
		text, rep, err := explainProgram(prog, req.Device)
		if err != nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		optimized := optimizedIR(prog, req.Device)
		json.NewEncoder(w).Encode(map[string]any{
			"report": rep, "text": text, "original_ir": original, "optimized_ir": optimized,
		})
	})
	mux.HandleFunc("GET /devices", func(w http.ResponseWriter, r *http.Request) {
		cors(w)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(device.List())
	})
	mux.HandleFunc("GET /bench/history", func(w http.ResponseWriter, r *http.Request) {
		cors(w)
		w.Header().Set("Content-Type", "application/json")
		names, err := localArtifactHistory(benchDir)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			json.NewEncoder(w).Encode(map[string]string{"error": "benchmark history unavailable"})
			return
		}
		json.NewEncoder(w).Encode(names)
	})
	mux.HandleFunc("GET /bench/{artifact}", func(w http.ResponseWriter, r *http.Request) {
		cors(w)
		w.Header().Set("Content-Type", "application/json")
		id := r.PathValue("artifact")
		if id == "latest" {
			id = "latest.json"
		} else if _, err := time.Parse("20060102T150405.000000000Z.json", id); err != nil {
			w.WriteHeader(http.StatusNotFound)
			json.NewEncoder(w).Encode(map[string]string{"error": "unknown benchmark artifact"})
			return
		}
		body, err := readLocalArtifact(benchDir, id)
		if err != nil {
			w.WriteHeader(http.StatusNotFound)
			json.NewEncoder(w).Encode(map[string]string{"error": "no benchmark artifact; run quell bench in this directory"})
			return
		}
		var probe struct {
			Schema string `json:"schema_version"`
		}
		if json.Unmarshal(body, &probe) != nil || probe.Schema != bench.SchemaV2 {
			w.WriteHeader(http.StatusConflict)
			json.NewEncoder(w).Encode(map[string]string{"error": "artifact is not quell-benchmark-v2"})
			return
		}
		w.Write(body)
	})

	return mux
}

func optimizedIR(prog *ir.Program, deviceID string) string {
	if deviceID == "" {
		return string(ir.CanonicalBytes(optimizer.Final(prog)))
	}
	prof, err := device.Get(deviceID)
	if err != nil {
		return ""
	}
	view, err := device.OptimizerView(prof)
	if err != nil {
		return ""
	}
	return string(ir.CanonicalBytes(optimizer.DeviceFinal(prog, view, prof.ID)))
}
