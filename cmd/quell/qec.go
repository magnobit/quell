package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/magnobit/quell/qec"
	"github.com/spf13/cobra"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

func decodeQEC(reader io.Reader) (qec.Request, error) {
	var request qec.Request
	raw, e := io.ReadAll(io.LimitReader(reader, (32<<20)+1))
	if e != nil {
		return request, e
	}
	if len(raw) > 32<<20 {
		return request, fmt.Errorf("QEC request exceeds 32 MiB")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if e = d.Decode(&request); e != nil {
		return request, e
	}
	if e = d.Decode(&struct{}{}); e != io.EOF {
		return request, fmt.Errorf("expected exactly one QEC JSON request")
	}
	return request, nil
}
func newQECCmd() *cobra.Command {
	return &cobra.Command{Use: "qec <inspect|run|decode|compare|reference|differential|lock|replay|benchmark|regression|resources|resources-replay|sweep|sweep-replay|assure|assurance-replay|profile|certify|certificate-replay> <request.json>", Short: "Bounded QEC experiments, assurance, certificates, profiles and assumed FT resources", Args: cobra.ExactArgs(2), SilenceUsage: true, RunE: func(cmd *cobra.Command, args []string) (runErr error) {
		switch args[0] {
		case "sweep", "sweep-replay", "assure", "assurance-replay", "profile":
			cmd.SilenceErrors = true
			defer func() {
				if runErr != nil {
					json.NewEncoder(cmd.ErrOrStderr()).Encode(struct {
						Schema string `json:"schema"`
						Code   string `json:"code"`
						Error  string `json:"error"`
					}{"quell-qec-error-v1", qecErrorCode(args[0], runErr), runErr.Error()})
				}
			}()
		}
		if args[0] == "certify" || args[0] == "certificate-replay" {
			return runCertificate(cmd, args[0], args[1])
		}
		file, e := os.Open(args[1])
		if e != nil {
			return e
		}
		defer file.Close()
		r, e := decodeQEC(file)
		if e != nil {
			return e
		}
		if r.Action != "" && r.Action != args[0] {
			return fmt.Errorf("QEC JSON action differs from command")
		}
		r.Action = args[0]
		ctx, cancel := context.WithTimeout(cmd.Context(), 90*time.Second)
		defer cancel()
		result, e := qec.Execute(ctx, r)
		if result.Data != nil {
			if err := json.NewEncoder(cmd.OutOrStdout()).Encode(result); err != nil {
				return err
			}
		}
		if e != nil {
			return e
		}
		if qec.Rejected(result) {
			return fmt.Errorf("QEC evidence failed or not established; inspect JSON")
		}
		return nil
	}}
}
func registerQEC(mux *http.ServeMux) {
	mux.HandleFunc("OPTIONS /qec", func(w http.ResponseWriter, r *http.Request) { portableHeaders(w); w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("POST /qec", func(w http.ResponseWriter, r *http.Request) {
		portableHeaders(w)
		w.Header().Set("Content-Type", "application/json")
		r.Body = http.MaxBytesReader(w, r.Body, 32<<20)
		request, e := decodeQEC(r.Body)
		if e != nil {
			qecAPIError(w, "INVALID_REQUEST", e)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		out, e := qec.Execute(ctx, request)
		if e != nil {
			qecAPIError(w, qecErrorCode(request.Action, e), e)
			return
		}
		json.NewEncoder(w).Encode(out)
	})
}

func qecAPIError(w http.ResponseWriter, code string, e error) {
	status := http.StatusBadRequest
	if errors.Is(e, context.Canceled) {
		code = "CANCELED"
		status = 499
	}
	if errors.Is(e, context.DeadlineExceeded) {
		code = "DEADLINE_EXCEEDED"
		status = http.StatusRequestTimeout
	}
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}{e.Error(), code})
}

func qecErrorCode(action string, e error) string {
	if errors.Is(e, context.Canceled) {
		return "CANCELED"
	}
	if errors.Is(e, context.DeadlineExceeded) {
		return "DEADLINE_EXCEEDED"
	}
	if strings.Contains(action, "replay") {
		return "INVALID_EVIDENCE"
	}
	if strings.Contains(e.Error(), "unsupported") || strings.Contains(e.Error(), "supports") {
		return "UNSUPPORTED_REQUEST"
	}
	return "REQUEST_REJECTED"
}

// certificateRequest is the JSON body of quell qec certify / certificate-replay.
type certificateRequest struct {
	Schema      string                 `json:"schema"`
	Record      *qec.ShotRecord        `json:"record"`
	Request     qec.CertificateRequest `json:"request"`
	Certificate *qec.Certificate       `json:"certificate,omitempty"`
}

func runCertificate(cmd *cobra.Command, action, path string) error {
	raw, err := readLimitedFile(path, 256<<20)
	if err != nil {
		return err
	}
	var body certificateRequest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		return err
	}
	if body.Schema != "quell-qec-certificate-request-v1" {
		return fmt.Errorf("expected schema quell-qec-certificate-request-v1")
	}
	if action == "certificate-replay" {
		if body.Certificate == nil {
			return fmt.Errorf("certificate-replay needs a certificate")
		}
		if err := qec.ReplayCertificate(body.Certificate, body.Record, body.Request); err != nil {
			return err
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]any{"schema": "quell-qec-certificate-replay-v1", "status": "REPLAYED", "checksum": body.Certificate.Checksum})
	}
	c, err := qec.Certify(body.Record, body.Request)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(cmd.OutOrStdout())
	enc.SetIndent("", "  ")
	return enc.Encode(c)
}
