package lsp

import (
	"strings"
)

func applyDocumentChange(text string, span *lspRange, replacement string) (string, bool) {
	if span == nil {
		return replacement, true
	}
	start, ok := documentOffset(text, span.Start)
	if !ok {
		return text, false
	}
	end, ok := documentOffset(text, span.End)
	if !ok || end < start {
		return text, false
	}
	return text[:start] + replacement + text[end:], true
}

func documentOffset(text string, pos position) (int, bool) {
	if pos.Line < 0 || pos.Character < 0 {
		return 0, false
	}
	offset := 0
	for range pos.Line {
		index := strings.IndexByte(text[offset:], '\n')
		if index < 0 {
			return 0, false
		}
		offset += index + 1
	}
	line, _, _ := strings.Cut(text[offset:], "\n")
	line = strings.TrimSuffix(line, "\r")
	units := 0
	for index, r := range line {
		if units == pos.Character {
			return offset + index, true
		}
		units++
		if r > 0xffff {
			units++
		}
		if units > pos.Character {
			return 0, false
		}
	}
	return offset + len(line), units == pos.Character
}
