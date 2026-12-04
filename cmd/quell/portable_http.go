package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"time"

	"github.com/magnobit/quell/analysis"
	"github.com/magnobit/quell/portable"
)

func registerPortableCheck(mux *http.ServeMux, benchDir string) {
	for _, action := range []string{"check", "plan", "run", "hybrid"} {
		mux.HandleFunc("OPTIONS /portable/"+action, func(w http.ResponseWriter, _ *http.Request) { portableHeaders(w); w.WriteHeader(http.StatusNoContent) })
		mux.HandleFunc("POST /portable/"+action, func(w http.ResponseWriter, r *http.Request) {
			portableHeaders(w)
			w.Header().Set("Content-Type", "application/json")
			var request struct {
				Code           string            `json:"code"`
				Target         portable.Target   `json:"target"`
				Targets        []portable.Target `json:"targets"`
				Plan           *portable.Plan    `json:"plan"`
				VariantIndex   int               `json:"variant_index"`
				MaxEvaluations int               `json:"max_evaluations"`
			}
			r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)
			decoder := json.NewDecoder(r.Body)
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&request); err != nil {
				portableError(w, http.StatusBadRequest, err)
				return
			}
			if err := decoder.Decode(&struct{}{}); err != io.EOF {
				portableError(w, http.StatusBadRequest, fmt.Errorf("expected exactly one JSON request"))
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
			defer cancel()
			var result any
			var err error
			switch action {
			case "check":
				result, err = portable.Check(ctx, request.Code, request.Target)
			case "plan":
				targets := request.Targets
				if len(targets) == 0 {
					targets = []portable.Target{request.Target}
				}
				result, err = portable.Build(ctx, request.Code, targets)
			case "run":
				if request.Plan != nil {
					result, err = portable.RunPlan(ctx, request.Code, *request.Plan, request.VariantIndex)
				} else {
					result, err = portable.Run(ctx, request.Code, request.Target)
				}
			case "hybrid":
				if len(request.Target.ClassicalRegisters) > 0 {
					err = fmt.Errorf("hybrid exact objectives do not return classical register views")
				} else if len(request.Target.Observables) != 1 {
					err = fmt.Errorf("hybrid requires exactly one observable")
				} else if request.Target.Engine != "" && request.Target.Engine != "auto" && request.Target.Engine != "local-statevector" {
					err = fmt.Errorf("hybrid supports local-statevector")
				} else if request.Target.Device != "" && request.Target.Device != "local-statevector" {
					err = fmt.Errorf("hybrid uses the local prepared runtime; device routing is unsupported")
				} else {
					result, err = portable.HybridMinimize(ctx, request.Code, request.Target.Observables[0], request.Target.Parameters, analysis.MinOptions{MaxEvaluations: request.MaxEvaluations}, request.Target.MemoryBytes)
				}
			}
			if err != nil {
				portableError(w, http.StatusUnprocessableEntity, err)
				return
			}
			_ = json.NewEncoder(w).Encode(result)
		})
	}
	mux.HandleFunc("GET /portable/engines", func(w http.ResponseWriter, r *http.Request) {
		portableHeaders(w)
		w.Header().Set("Content-Type", "application/json")
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
		defer cancel()
		result, err := portable.Engines(ctx, r.URL.Query().Get("probe") == "true")
		if err != nil {
			portableError(w, http.StatusUnprocessableEntity, err)
			return
		}
		_ = json.NewEncoder(w).Encode(result)
	})
	directory := filepath.Join(filepath.Dir(benchDir), "stage4")
	mux.HandleFunc("GET /portable/bench/history", func(w http.ResponseWriter, r *http.Request) {
		portableHeaders(w)
		w.Header().Set("Content-Type", "application/json")
		names, err := localArtifactHistory(directory)
		if err != nil {
			portableError(w, http.StatusNotFound, err)
			return
		}
		_ = json.NewEncoder(w).Encode(names)
	})
	mux.HandleFunc("GET /portable/bench/{artifact}", func(w http.ResponseWriter, r *http.Request) {
		portableHeaders(w)
		w.Header().Set("Content-Type", "application/json")
		id := r.PathValue("artifact")
		if id == "latest" {
			id = "latest.json"
		}
		if filepath.Base(id) != id || filepath.Ext(id) != ".json" {
			portableError(w, http.StatusBadRequest, fmt.Errorf("invalid artifact name"))
			return
		}
		body, err := readLocalArtifact(directory, id)
		if err != nil {
			portableError(w, http.StatusNotFound, err)
			return
		}
		_, _ = w.Write(body)
	})
}

func portableError(w http.ResponseWriter, status int, err error) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}
func portableHeaders(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
}
