package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/magnobit/quell/assurance"
	"github.com/spf13/cobra"
	"io"
	"net/http"
	"os"
	"time"
)

func decodeAssurance(reader io.Reader) (assurance.Request, error) {
	var r assurance.Request
	raw, e := io.ReadAll(io.LimitReader(reader, (4<<20)+1))
	if e != nil {
		return r, e
	}
	if len(raw) > 4<<20 {
		return r, fmt.Errorf("assurance request exceeds 4 MiB")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if e := decoder.Decode(&r); e != nil {
		return r, e
	}
	if e := decoder.Decode(&struct{}{}); e != io.EOF {
		return r, fmt.Errorf("expected one JSON request")
	}
	return r, nil
}
func newAssuranceCmd() *cobra.Command {
	c := &cobra.Command{Use: "assure <request.json>", SilenceUsage: true, Short: "Bounded Stage 5 verification, replay, resource and strategy evidence", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		file, e := os.Open(args[0])
		if e != nil {
			return e
		}
		defer file.Close()
		request, e := decodeAssurance(file)
		if e != nil {
			return e
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), 90*time.Second)
		defer cancel()
		result, e := assurance.Execute(ctx, request)
		if result.Data != nil {
			if enc := json.NewEncoder(cmd.OutOrStdout()).Encode(result); enc != nil {
				return enc
			}
		}
		if e != nil {
			return e
		}
		if assurance.Rejected(result) {
			return fmt.Errorf("assurance gate failed or was not established; see JSON evidence")
		}
		return nil
	}}
	c.AddCommand(newReceiptCmd())
	return c
}
func registerAssurance(mux *http.ServeMux) {
	mux.HandleFunc("OPTIONS /assurance", func(w http.ResponseWriter, r *http.Request) { portableHeaders(w); w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("POST /assurance", func(w http.ResponseWriter, r *http.Request) {
		portableHeaders(w)
		w.Header().Set("Content-Type", "application/json")
		r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
		request, e := decodeAssurance(r.Body)
		if e != nil {
			portableError(w, 400, e)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		result, e := assurance.Execute(ctx, request)
		if e != nil {
			portableError(w, 400, e)
			return
		}
		json.NewEncoder(w).Encode(result)
	})
}
