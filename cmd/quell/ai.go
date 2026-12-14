// Copyright 2026 Magnobit, Inc. All rights reserved.

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"

	quelldocs "github.com/magnobit/quell"
	"github.com/magnobit/quell/askdocs"
	"github.com/magnobit/quell/convert"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/migrate"
	"github.com/spf13/cobra"
)

func newAskCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "ask <question>",
		Short:   "AI assistant for Quell and quantum computing (Claude when ANTHROPIC_API_KEY is set, local doc search otherwise)",
		Example: `  quell ask "how does Grover's algorithm work?"`,
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			question := strings.Join(args, " ")
			apiKey := os.Getenv("ANTHROPIC_API_KEY")
			if apiKey == "" {
				fmt.Println(askdocs.Answer(question, quelldocs.Docs()))
				return nil
			}
			response, err := callClaude(apiKey, quellSystemPrompt(), question)
			if err != nil {
				fmt.Println(askdocs.Answer(question, quelldocs.Docs()))
				return nil
			}
			fmt.Println(response)
			return nil
		},
	}
}

func newConvertCmd() *cobra.Command {
	var allowPartial bool
	cmd := &cobra.Command{
		Use:   "convert <file.py|file.qasm|file.qs>",
		Short: "Convert OpenQASM/Qiskit/Cirq/Q#/Braket to Quell",
		Long: `Convert circuits into Quell.

  • .qasm / .qasm2 / .qasm3 — OpenQASM → Quell
  • .py — Qiskit/Cirq/Braket → Quell
  • .qs — Q# → Quell

All of the above convert locally — no API key, no network call. When the
local converter can't fully handle a Python file, set ANTHROPIC_API_KEY for
an LLM-assisted second pass (export ANTHROPIC_API_KEY=your-key).

Export Quell → other languages with:
  quell compile --target qiskit|cirq|openqasm|openqasm2|braket|qsharp file.quell`,
		Example: `  quell convert bell.qasm
  quell convert my_qiskit_circuit.py
  quell compile --target qsharp bell.quell`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path := args[0]
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			src := string(data)
			lang := convert.DetectLanguage(src, path)

			result, mErr := migrate.ToQuell(src, lang)
			if mErr == nil && strings.TrimSpace(result.Quell) != "" {
				fmt.Print(result.Quell)
				for _, w := range result.Warnings {
					fmt.Fprintf(os.Stderr, "warning: %s\n", w)
				}
				// A warning means part of the source was dropped or
				// approximated: the output is not the same circuit.
				if len(result.Warnings) > 0 && !allowPartial {
					cmd.SilenceUsage = true
					return fmt.Errorf("conversion incomplete: %d warning(s); the Quell above is not equivalent to the input (pass --allow-partial to exit 0 anyway)", len(result.Warnings))
				}
				return nil
			}

			apiKey := os.Getenv("ANTHROPIC_API_KEY")
			if apiKey == "" || !migrate.IsPythonish(lang, result.Language) {
				if mErr != nil {
					return mErr
				}
				return fmt.Errorf("conversion produced no Quell output")
			}
			prompt := fmt.Sprintf(`Convert the following %s quantum code to Quell language.

Quell syntax: one gate per line, uppercase gate name, then qubit indices, then args.
Examples:
  H 0
  CNOT 0 1
  RX 1.5708 0
  MEASURE

Only output valid Quell code. Ignore commented-out gates.

Source (%s):
%s`, lang, lang, src)

			response, err := callClaude(apiKey, "You are a quantum programming expert who converts Qiskit, Cirq, Q#, Braket, and OpenQASM to Quell.", prompt)
			if err != nil {
				return err
			}
			quell, err := validateAIQuell(response)
			if err != nil {
				cmd.SilenceUsage = true
				return err
			}
			fmt.Print(quell)
			fmt.Fprintln(os.Stderr, "warning: AI-assisted conversion — it parses as Quell, but check it against your original circuit before running it on hardware")
			return nil
		},
	}
	cmd.Flags().BoolVar(&allowPartial, "allow-partial", false, "exit 0 even when parts of the source could not be converted")
	return cmd
}

func callClaude(apiKey, systemPrompt, userMessage string) (string, error) {
	body := map[string]any{
		// Thinking is on by default on this model and counts toward max_tokens.
		"model":      "claude-haiku-5-5",
		"max_tokens": 16000,
		"system":     systemPrompt,
		"messages": []map[string]string{
			{"role": "user", "content": userMessage},
		},
	}

	b, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", "https://api.anthropic.com/v1/messages", bytes.NewReader(b))
	req.Header.Set("x-api-key", apiKey)
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("content-type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("API error: %w", err)
	}
	defer resp.Body.Close()

	data, _ := io.ReadAll(resp.Body)
	var result struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		StopReason string `json:"stop_reason"`
		Error      struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return "", fmt.Errorf("Claude returned an unreadable response (HTTP %d)", resp.StatusCode)
	}

	if result.Error.Message != "" {
		return "", fmt.Errorf("Claude error: %s", result.Error.Message)
	}
	switch result.StopReason {
	case "refusal":
		return "", fmt.Errorf("Claude declined this request")
	case "max_tokens":
		return "", fmt.Errorf("Claude's answer was cut off before it finished")
	}
	// Thinking blocks come first; the answer is in the text blocks.
	var text strings.Builder
	for _, block := range result.Content {
		if block.Type == "text" {
			text.WriteString(block.Text)
		}
	}
	if strings.TrimSpace(text.String()) == "" {
		return "", fmt.Errorf("empty response from Claude")
	}
	return text.String(), nil
}

var codeFenceRe = regexp.MustCompile("(?s)^\\s*```[a-zA-Z]*\\n(.*?)\\n?```\\s*$")

// validateAIQuell strips a Markdown code fence and refuses output that the
// Quell parser rejects, so a model mistake is never printed as a program.
func validateAIQuell(text string) (string, error) {
	if m := codeFenceRe.FindStringSubmatch(text); m != nil {
		text = m[1]
	}
	text = strings.TrimSpace(text) + "\n"
	if _, err := parser.Parse(text); err != nil {
		return "", fmt.Errorf("the AI-assisted conversion is not valid Quell (%v); convert this file by hand or export OpenQASM 3 from your SDK", err)
	}
	return text, nil
}

func quellSystemPrompt() string {
	return `You are the Quell AI assistant — a helpful expert on the Quell quantum circuit language and QubitLabs learning platform.

Quell is a readable, provider-independent quantum programming language and compiler toolchain built by Magnobit.
The compiler and runtime are proprietary. The public quell-cli is a separately licensed CLI. Do not call this compiler open-source, MIT, or Apache-2.0.
- Website: https://qubitlabs.magnobit.com
- Public CLI: https://github.com/magnobit/quell-cli
- One-gate-per-line syntax, plus the control flow that SPEC.md documents
- Compiles to OpenQASM 2, OpenQASM 3, Qiskit, Cirq, Braket, or Q#
- Qiskit, Cirq, and Q# are not single-vendor languages. A successful compile is not a live device run.
- Do not claim Quell is the simplest language, faster than CUDA-Q or Qiskit, or able to run on any platform.
- CUDA-Q and QIR are not current compile targets. A local simulator fallback is not a GPU run.

You help users:
1. Write Quell circuits
2. Understand quantum algorithms
3. Convert between Quell and other quantum languages
4. Understand which backend to use for their use case

Keep answers concise and include code examples in Quell where relevant.`
}
