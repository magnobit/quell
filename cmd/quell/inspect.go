// Copyright 2026 Magnobit, Inc. All rights reserved.

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/magnobit/quell/compile"
	"github.com/magnobit/quell/device"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/optimizer"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/internal/qir"
	"github.com/spf13/cobra"
)

func newInspectCmd() *cobra.Command {
	var kind, deviceID, routing string
	var routingSeed int64
	var explain, asJSON bool
	cmd := &cobra.Command{
		Use:   "inspect [kind] <file.quell>",
		Short: "Print the parse, canonical IR, optimized IR, QIR subset, or an optimizer explain log",
		Example: `  quell inspect optimized examples/bell.quell --explain
  quell inspect examples/bell.quell --kind optimized --explain --device heavyhex-toy`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			file := args[0]
			selected := kind
			if len(args) == 2 {
				selected = args[0]
				file = args[1]
			}
			buf, err := os.ReadFile(file)
			if err != nil {
				return err
			}
			c, err := parser.Parse(string(buf))
			if err != nil {
				return err
			}
			prog := ir.Lower(c)
			out := cmd.OutOrStdout()
			if routing != "" {
				routed, report, err := routedExplain(prog, deviceID, routing, routingSeed)
				if err != nil {
					return err
				}
				if asJSON {
					enc := json.NewEncoder(out)
					enc.SetIndent("", "  ")
					return enc.Encode(report)
				}
				_, err = fmt.Fprintf(out, "routing %s seed=%d swaps=%d depth=%d layout=%v\n%s", report.Routing.Method, report.Routing.Seed, report.Routing.Swaps, report.Routing.Depth, report.Routing.FinalLayout, ir.CanonicalBytes(routed))
				return err
			}
			if asJSON && !explain && deviceID == "" {
				return fmt.Errorf("--json prints the optimizer explain report; pass --explain")
			}
			if explain || deviceID != "" {
				text, rep, err := explainProgram(prog, deviceID)
				if err != nil {
					return err
				}
				if asJSON {
					enc := json.NewEncoder(out)
					enc.SetIndent("", "  ")
					return enc.Encode(rep)
				}
				_, err = fmt.Fprint(out, text)
				return err
			}
			opt, _ := optimizer.Optimize(prog)
			switch strings.ToLower(selected) {
			case "ir":
				_, err = fmt.Fprint(out, string(ir.CanonicalBytes(prog)))
			case "optimized":
				_, err = fmt.Fprint(out, string(ir.CanonicalBytes(opt)))
			case "qir":
				text, qerr := qir.Emit(prog)
				if qerr != nil {
					return qerr
				}
				_, err = fmt.Fprint(out, text)
			default:
				_, err = fmt.Fprintf(out, "functions %d\ngates %d\n", len(c.Functions), len(c.Instructions))
			}
			return err
		},
	}
	cmd.Flags().StringVar(&kind, "kind", "ast", "ast, ir, optimized, or qir. With two arguments the first word is the kind.")
	cmd.Flags().BoolVar(&explain, "explain", false, "print pass name, gate counts, depth, and target dependency")
	cmd.Flags().StringVar(&deviceID, "device", "", "device profile for explain (not a compile --target language)")
	cmd.Flags().StringVar(&routing, "routing", "", "routing method: shortest, lookahead, sabre")
	cmd.Flags().Int64Var(&routingSeed, "routing-seed", 1, "deterministic SABRE tie-breaking seed")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the explain report as quell-optimizer-explain-v1 JSON")
	return cmd
}

func explainProgram(prog *ir.Program, deviceID string) (string, optimizer.ExplainReport, error) {
	if deviceID == "" {
		steps := optimizer.Explain(prog)
		return optimizer.FormatExplain(steps), optimizer.Report("none", prog, steps), nil
	}
	prof, err := device.Get(deviceID)
	if err != nil {
		return "", optimizer.ExplainReport{}, err
	}
	if err := device.CheckProgram(prof, prog); err != nil {
		return "", optimizer.ExplainReport{}, err
	}
	view, err := device.OptimizerView(prof)
	if err != nil {
		return "", optimizer.ExplainReport{}, err
	}
	steps := optimizer.ExplainDevice(prog, view, prof.ID)
	header := fmt.Sprintf("device: %s\nschema: %s\nkind: %s\nqubits: %d (%s)\ntopology: %s\nnative: %s\ndynamic: %v\nnote: %s\ncalibration: %s\n\n",
		prof.ID, prof.Schema, prof.Kind, prof.Qubits, prof.QubitState, prof.Topology, strings.Join(prof.Native, ","), prof.Dynamic, prof.Note, prof.Calibration)
	return header + optimizer.FormatExplain(steps), optimizer.Report(prof.ID, prog, steps), nil
}

func routedExplain(prog *ir.Program, id, method string, seed int64) (*ir.Program, optimizer.ExplainReport, error) {
	routed, route, err := compile.RouteDevice(prog, id, method, seed, true)
	if err != nil {
		return nil, optimizer.ExplainReport{}, err
	}
	report := optimizer.Report(id, prog, nil)
	report.Final = optimizer.Report(id, routed, nil).Final
	report.Routing = route
	return routed, report, nil
}
