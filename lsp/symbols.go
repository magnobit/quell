package lsp

import (
	"encoding/json"
	"sort"
	"strings"
	"unicode/utf16"

	"github.com/magnobit/quell/internal/parser"
)

type documentSymbol struct {
	Name           string   `json:"name"`
	Kind           int      `json:"kind"`
	Range          lspRange `json:"range"`
	SelectionRange lspRange `json:"selectionRange"`
}

func (s *server) documentSymbols(id json.RawMessage, uri string) {
	result := []documentSymbol{}
	text, ok := s.docs[uri]
	if !ok {
		s.respond(id, result)
		return
	}
	lines := docLines(text)
	add := func(name string, kind, first, last int, folded bool) {
		if first < 1 || first > len(lines) {
			return
		}
		line := strings.TrimRight(lines[first-1], "\r")
		for i, span := range identRe.FindAllStringIndex(line, -1) {
			token := line[span[0]:span[1]]
			if i == 0 || (token != name && !(folded && strings.EqualFold(token, name))) {
				continue
			}
			if last < first || last > len(lines) {
				last = first
			}
			start := len(utf16.Encode([]rune(line[:span[0]])))
			end := start + len(token)
			result = append(result, documentSymbol{
				Name: token, Kind: kind,
				Range:          lspRange{Start: position{Line: first - 1}, End: position{Line: last - 1, Character: len(utf16.Encode([]rune(strings.TrimRight(lines[last-1], "\r"))))}},
				SelectionRange: lspRange{Start: position{Line: first - 1, Character: start}, End: position{Line: first - 1, Character: end}},
			})
			return
		}
	}
	for _, macro := range macrosIn(text) {
		add(macro.Name, 12, macro.Line, macro.Line, true)
	}
	for _, qubit := range qubitDeclsIn(text) {
		add(qubit.Name, 13, qubit.Line, qubit.Line, false)
	}
	if circuit, err := parser.Parse(text); err == nil {
		for _, fn := range circuit.Functions {
			add(fn.Name, 12, fn.Line, fn.EndLine, false)
		}
		for _, fn := range circuit.Quantum {
			add(fn.Name, 12, fn.Line, fn.Line, false)
		}
		for _, reg := range circuit.Registers {
			add(reg.Name, 18, reg.Line, reg.Line, false)
		}
		for _, obs := range circuit.Observables {
			add(obs.Name, 14, obs.Line, obs.Line, false)
		}
	}
	sort.SliceStable(result, func(i, j int) bool {
		a, b := result[i].SelectionRange.Start, result[j].SelectionRange.Start
		return a.Line < b.Line || (a.Line == b.Line && a.Character < b.Character)
	})
	s.respond(id, result)
}
