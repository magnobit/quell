package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/magnobit/quell/internal/check"
	"github.com/magnobit/quell/internal/parser"
)

type macroSite struct {
	Path  string
	Line  int
	Token int
}

func sourceKey(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	path = filepath.Clean(path)
	if runtime.GOOS == "windows" {
		path = strings.ToLower(path)
	}
	return path
}

type macroOccurrence struct {
	path               string
	byteStart, byteEnd int
	site               macroSite
	declaration        macroSite
	uri                string
	span               lspRange
	name               string
	definition         bool
	host               bool
	quantum            bool
}

type macroUnit struct {
	key      string
	bindings []macroOccurrence
	files    map[string]bool
	err      error
}

func (s *server) macroSnapshot(ctx context.Context, current string, overlays map[string][]byte) ([]macroUnit, error) {
	paths := map[string]string{}
	add := func(path string) error {
		paths[sourceKey(path)] = path
		if len(paths) > 256 {
			return fmt.Errorf("workspace exceeds the symbol index limit of 256 Quell files")
		}
		return nil
	}
	for uri := range s.docs {
		if path, err := uriToPath(uri); err == nil {
			if err := add(path); err != nil {
				return nil, err
			}
		}
	}
	path, err := uriToPath(current)
	if err != nil {
		return nil, err
	}
	if err := add(path); err != nil {
		return nil, err
	}
	visited := 0
	for _, root := range s.roots {
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			visited++
			if visited > 12000 {
				return fmt.Errorf("workspace exceeds the symbol index directory scan limit")
			}
			if entry.IsDir() && path != root && (strings.HasPrefix(entry.Name(), ".") || entry.Name() == "node_modules") {
				return filepath.SkipDir
			}
			if entry.Type().IsRegular() && strings.EqualFold(filepath.Ext(path), ".quell") {
				return add(path)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	keys := make([]string, 0, len(paths))
	for key := range paths {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	sources := make(map[string][]byte)
	total := 0
	read := func(path string) ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		key := sourceKey(path)
		if data, ok := sources[key]; ok {
			return data, nil
		}
		if len(sources) >= 512 {
			return nil, fmt.Errorf("workspace import index exceeds 512 source files")
		}
		data, edited := overlays[key]
		var err error
		if !edited {
			data, err = s.readIndexSource(path)
		}
		if err != nil {
			return nil, err
		}
		total += len(data)
		if total > 4<<20 {
			return nil, fmt.Errorf("workspace source index exceeds 4 MiB")
		}
		sources[key] = data
		return data, nil
	}
	var units []macroUnit
	for _, key := range keys {
		unit := macroUnit{key: key, files: map[string]bool{}}
		path := paths[key]
		readUnit := func(path string) ([]byte, error) {
			unit.files[sourceKey(path)] = true
			return read(path)
		}
		body, err := readUnit(path)
		if err == nil {
			circuit, lines, bindings, parseErr := parser.ParseSymbolUnit(ctx, path, string(body), readUnit)
			err = parseErr
			for _, binding := range bindings {
				if binding.Quantum {
					site, siteErr := s.quantumOccurrence(binding)
					if siteErr != nil {
						err = siteErr
						break
					}
					unit.bindings = append(unit.bindings, site)
				} else {
					unit.bindings = append(unit.bindings, s.macroOccurrence(binding))
				}
			}
			if err == nil {
				var host []check.HostSymbolBinding
				host, err = check.HostSymbolBindings(ctx, circuit)
				for _, binding := range host {
					record, spanErr := s.hostOccurrence(lines, binding)
					if spanErr != nil {
						err = spanErr
						break
					}
					unit.bindings = append(unit.bindings, record)
				}
			}
		}
		unit.err = err
		units = append(units, unit)
	}
	return units, ctx.Err()
}

func (s *server) readIndexSource(path string) ([]byte, error) {
	for uri, text := range s.docs {
		if open, err := uriToPath(uri); err == nil && sourceKey(open) == sourceKey(path) {
			if len(text) > 128<<10 {
				return nil, fmt.Errorf("index source exceeds 128 KiB: %s", path)
			}
			return []byte(text), nil
		}
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 128<<10 {
		return nil, fmt.Errorf("unsupported index source: %s", path)
	}
	body, err := io.ReadAll(io.LimitReader(file, (128<<10)+1))
	if len(body) > 128<<10 {
		return nil, fmt.Errorf("index source exceeds 128 KiB: %s", path)
	}
	return body, err
}

func (s *server) macroOccurrence(binding parser.MacroBinding) macroOccurrence {
	line := binding.Occurrence
	index := 0
	if binding.IsDeclaration {
		index = 1
	}
	code, _, _ := strings.Cut(line.Text, "//")
	words := identRe.FindAllStringIndex(code, index+1)
	span := words[index]
	pos := func(offset int) position {
		return position{Line: line.Line - 1, Character: len(utf16.Encode([]rune(code[:offset])))}
	}
	uri := pathToURI(line.Path)
	for openURI := range s.docs {
		if path, err := uriToPath(openURI); err == nil && sourceKey(path) == sourceKey(line.Path) {
			uri = openURI
			break
		}
	}
	return macroOccurrence{
		path: line.Path, byteStart: span[0], byteEnd: span[1],
		site:        macroSite{sourceKey(line.Path), line.Line, index},
		declaration: macroSite{sourceKey(binding.Declaration.Path), binding.Declaration.Line, 1},
		uri:         uri, span: lspRange{Start: pos(span[0]), End: pos(span[1])}, name: code[span[0]:span[1]], definition: binding.IsDeclaration,
	}
}

func (s *server) quantumOccurrence(binding parser.MacroBinding) (macroOccurrence, error) {
	locate := func(line parser.SourceLine, col int) (int, []int, error) {
		for i, span := range identRe.FindAllStringIndex(line.Text, -1) {
			if span[0] == col-1 {
				return i, span, nil
			}
		}
		return 0, nil, fmt.Errorf("quantum function token has no source span at line %d:%d", line.Line, col)
	}
	line := binding.Occurrence
	ordinal, span, err := locate(line, binding.OccurrenceColumn)
	if err != nil {
		return macroOccurrence{}, err
	}
	decl := binding.Declaration
	declOrdinal, _, err := locate(decl, binding.DeclarationColumn)
	if err != nil {
		return macroOccurrence{}, err
	}
	pos := func(i int) position {
		return position{Line: line.Line - 1, Character: len(utf16.Encode([]rune(line.Text[:i])))}
	}
	uri := pathToURI(line.Path)
	for open := range s.docs {
		if path, err := uriToPath(open); err == nil && sourceKey(path) == sourceKey(line.Path) {
			uri = open
			break
		}
	}
	return macroOccurrence{path: line.Path, byteStart: span[0], byteEnd: span[1],
		site:        macroSite{sourceKey(line.Path), line.Line, ordinal},
		declaration: macroSite{sourceKey(decl.Path), decl.Line, declOrdinal},
		uri:         uri, span: lspRange{Start: pos(span[0]), End: pos(span[1])},
		name: line.Text[span[0]:span[1]], definition: binding.IsDeclaration, quantum: true}, nil
}

func (s *server) hostOccurrence(lines []parser.SourceLine, binding check.HostSymbolBinding) (macroOccurrence, error) {
	locate := func(span check.HostSymbolSpan) (parser.SourceLine, int, int, error) {
		if span.Line < 1 || span.Line > len(lines) {
			return parser.SourceLine{}, 0, 0, fmt.Errorf("host symbol has no source line")
		}
		line := lines[span.Line-1]
		text := line.Text
		start := len(text) - len(strings.TrimLeft(text, " \t"))
		offset := start + span.Column - 1
		if offset >= 0 && offset+len(span.Name) <= len(text) && text[offset:offset+len(span.Name)] == span.Name {
			for index, token := range identRe.FindAllStringIndex(text, -1) {
				// The parser supplies the byte offset. The ordinal is only
				// the identity used to compare a token before and after edits.
				if token[0] == offset && token[1] == offset+len(span.Name) {
					return line, index, offset, nil
				}
			}
		}
		return line, 0, 0, fmt.Errorf("cannot locate exact source span for host name %q on line %d (parser column %d)", span.Name, line.Line, span.Column)
	}
	line, ordinal, start, err := locate(binding.Occurrence)
	if err != nil {
		return macroOccurrence{}, err
	}
	decl, declOrdinal, _, err := locate(binding.Declaration)
	if err != nil {
		return macroOccurrence{}, err
	}
	end := start + len(binding.Occurrence.Name)
	pos := func(offset int) position {
		return position{Line: line.Line - 1, Character: len(utf16.Encode([]rune(line.Text[:offset])))}
	}
	uri := pathToURI(line.Path)
	for open := range s.docs {
		if path, err := uriToPath(open); err == nil && sourceKey(path) == sourceKey(line.Path) {
			uri = open
			break
		}
	}
	return macroOccurrence{
		path: line.Path, byteStart: start, byteEnd: end,
		site:        macroSite{sourceKey(line.Path), line.Line, ordinal},
		declaration: macroSite{sourceKey(decl.Path), decl.Line, declOrdinal},
		uri:         uri, span: lspRange{Start: pos(start), End: pos(end)}, name: binding.Occurrence.Name,
		definition: binding.IsDeclaration, host: true,
	}, nil
}

var wholeIdentifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// semanticMacro handles only compiler-traced macro bindings. Other language
// constructs deliberately stay outside this workspace rename implementation.
func (s *server) semanticMacro(ctx context.Context, id json.RawMessage, uri string, pos position, rename *string, includeDeclaration, definition bool) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	units, err := s.macroSnapshot(ctx, uri, nil)
	fail := func(err error) bool {
		code := -32602
		if errors.Is(err, context.Canceled) {
			code = -32800
		}
		s.respondError(id, code, err.Error())
		return true
	}
	if err != nil {
		if definition && ctx.Err() == nil {
			return false
		}
		return fail(err)
	}
	path, _ := uriToPath(uri)
	key := sourceKey(path)
	var selected *macroOccurrence
	for _, unit := range units {
		if unit.err != nil {
			continue
		}
		for _, binding := range unit.bindings {
			if binding.site.Path != key || binding.span.Start.Line != pos.Line || pos.Character < binding.span.Start.Character || pos.Character >= binding.span.End.Character {
				continue
			}
			if selected != nil && selected.declaration != binding.declaration {
				return fail(fmt.Errorf("macro resolves to different declarations in different import contexts"))
			}
			selected = &binding
		}
	}
	if selected == nil {
		if definition {
			return false
		}
		if rename != nil {
			text := s.docs[uri]
			word, _, _, _ := wordAt(text, pos)
			_, isFunction := findFunction(text, word)
			_, isLocal := findLocal(text, word)
			local, hasBinding := bindingAt(text, pos, word)
			if _, isMacro := findMacro(text, word); isMacro || isFunction || isLocal || (hasBinding && local.fnLocal) || len(importTargets(uri, text)) > 0 {
				for _, unit := range units {
					if unit.key == key && unit.err != nil {
						return fail(fmt.Errorf("cannot resolve symbol: %w", unit.err))
					}
				}
				return fail(fmt.Errorf("rename requires an unambiguous compiler-resolved symbol in this source context"))
			}
			return false
		}
		return fail(fmt.Errorf("no supported compiler-resolved symbol at this position"))
	}
	var occurrences []macroOccurrence
	seen := map[macroSite]bool{}
	for _, unit := range units {
		if unit.err != nil || !unit.files[selected.declaration.Path] {
			continue
		}
		for _, binding := range unit.bindings {
			if binding.declaration == selected.declaration && !seen[binding.site] {
				occurrences = append(occurrences, binding)
				seen[binding.site] = true
			}
		}
	}
	if definition {
		for _, binding := range occurrences {
			if binding.definition {
				if err := ctx.Err(); err != nil {
					return fail(err)
				}
				s.respond(id, map[string]any{"uri": binding.uri, "range": binding.span})
				return true
			}
		}
		return false
	}
	if rename == nil {
		locations := []map[string]any{}
		for _, binding := range occurrences {
			if includeDeclaration || !binding.definition {
				locations = append(locations, map[string]any{"uri": binding.uri, "range": binding.span})
			}
		}
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		s.respond(id, locations)
		return true
	}
	name := *rename
	if _, builtin := parser.GateArity[strings.ToUpper(name)]; !wholeIdentifier.MatchString(name) || (!selected.host && builtin) || parser.IsReservedHostName(name) {
		return fail(fmt.Errorf("invalid or reserved macro name %q", name))
	}
	for _, unit := range units {
		affected := false
		for site := range seen {
			if unit.files[site.Path] {
				affected = true
				break
			}
		}
		if !affected {
			continue
		}
		if unit.err != nil {
			return fail(fmt.Errorf("cannot safely rename: dependent source does not compile: %w", unit.err))
		}
		for _, binding := range unit.bindings {
			if binding.declaration != selected.declaration && (seen[binding.site] || (!selected.host && !selected.quantum && !binding.host && !binding.quantum && strings.EqualFold(binding.name, name))) {
				return fail(fmt.Errorf("cannot safely rename: conflicting macro %q", binding.name))
			}
		}
	}
	// Recompile the hypothetical edit using the same importer and compare
	// every binding in affected units before producing a workspace edit.
	sort.Slice(occurrences, func(i, j int) bool {
		a, b := occurrences[i], occurrences[j]
		if a.site.Path != b.site.Path {
			return a.site.Path < b.site.Path
		}
		if a.site.Line != b.site.Line {
			return a.site.Line < b.site.Line
		}
		return a.byteStart > b.byteStart
	})
	editedFiles := map[string][]string{}
	for _, binding := range occurrences {
		if strings.Contains(filepath.ToSlash(binding.site.Path), "/.quell/pkg/") {
			return fail(fmt.Errorf("cannot rename a locked package source"))
		}
		lines := editedFiles[binding.site.Path]
		if lines == nil {
			body, err := s.readIndexSource(binding.path)
			if err != nil {
				return fail(err)
			}
			lines = docLines(string(body))
			editedFiles[binding.site.Path] = lines
		}
		index := binding.site.Line - 1
		line := lines[index]
		if binding.byteEnd > len(line) || line[binding.byteStart:binding.byteEnd] != binding.name {
			return fail(fmt.Errorf("source changed during rename, retry"))
		}
		lines[index] = line[:binding.byteStart] + name + line[binding.byteEnd:]
	}
	overlay := map[string][]byte{}
	for path, lines := range editedFiles {
		overlay[path] = []byte(strings.Join(lines, "\n"))
	}
	updated, err := s.macroSnapshot(ctx, uri, overlay)
	if err != nil {
		return fail(err)
	}
	if len(units) != len(updated) {
		return fail(fmt.Errorf("workspace changed during rename, retry"))
	}
	for i, unit := range units {
		for path := range overlay {
			if !unit.files[path] {
				continue
			}
			after := updated[i]
			if unit.key != after.key || after.err != nil || len(unit.bindings) != len(after.bindings) {
				return fail(fmt.Errorf("rename would change compilation of %s", unit.key))
			}
			for j, binding := range unit.bindings {
				if binding.site != after.bindings[j].site || binding.declaration != after.bindings[j].declaration {
					return fail(fmt.Errorf("rename would change symbol binding in %s", unit.key))
				}
			}
			break
		}
	}
	changes := map[string][]textEdit{}
	for _, binding := range occurrences {
		changes[binding.uri] = append(changes[binding.uri], textEdit{Range: binding.span, NewText: name})
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	s.respond(id, s.workspaceEdit(changes))
	return true
}

func (s *server) workspaceEdit(changes map[string][]textEdit) any {
	if !s.versionedEdits {
		return map[string]any{"changes": changes}
	}
	uris := make([]string, 0, len(changes))
	for uri := range changes {
		uris = append(uris, uri)
	}
	sort.Strings(uris)
	edits := make([]map[string]any, 0, len(uris))
	for _, uri := range uris {
		edits = append(edits, map[string]any{
			"textDocument": map[string]any{"uri": uri, "version": s.versions[uri]},
			"edits":        changes[uri],
		})
	}
	return map[string]any{"documentChanges": edits}
}
