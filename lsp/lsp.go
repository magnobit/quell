// Copyright 2026 Magnobit, Inc. All rights reserved.

// Package lsp is a minimal Language Server Protocol server for Quell,
// speaking JSON-RPC 2.0 over stdio (the standard LSP transport — any
// editor that can launch a subprocess and talk LSP, e.g. VS Code via a
// thin client extension, Neovim's built-in LSP client, or Helix, can use
// this directly by pointing it at `quell lsp`).
//
// Capabilities: diagnostics (parser.Parse's line-numbered errors and
// Circuit.Warnings, surfaced as red squiggles), documentFormatting (the
// format package, surfaced as format-on-save), hover and completion for
// built-in gates/keywords and user-defined gate macros (see gates.go and
// features.go), go-to-definition for macro invocations and import lines,
// and rename — deliberately scoped to macro names only, see the doc
// comment on rename in features.go for why anything broader isn't safe
// without cross-file/import-splice awareness this server doesn't have yet.
package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"

	"github.com/magnobit/quell/format"
	"github.com/magnobit/quell/internal/check"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/qerr"
)

// ProtocolVersion identifies the supported extension-to-server contract.
const ProtocolVersion = "0.2.0"

// Run starts the LSP server, reading requests from r and writing
// responses/notifications to w. It blocks until r is closed (e.g. the
// client sent "exit", or its stdio pipe closed).
func Run(r io.Reader, w io.Writer) error {
	s := &server{
		docs:     map[string]string{},
		versions: map[string]*int{},
		out:      w,
		mu:       &sync.Mutex{},
	}
	return s.loop(r)
}

type server struct {
	versions       map[string]*int
	versionedEdits bool
	beforeResponse func()
	roots          []string
	docs           map[string]string // URI -> current content
	out            io.Writer
	mu             *sync.Mutex // serializes writes to out
}

// ─── JSON-RPC 2.0 / LSP framing ──────────────────────────────────────────

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (s *server) loop(r io.Reader) error {
	var jobs sync.Mutex
	var workers sync.WaitGroup
	pending := map[string]context.CancelFunc{}
	cancelJobs := func() {
		jobs.Lock()
		for _, cancel := range pending {
			cancel()
		}
		jobs.Unlock()
		workers.Wait()
	}
	defer cancelJobs()
	startSemantic := func(id json.RawMessage, uri string, pos position, newName *string, includeDeclaration, definition bool) {
		key := string(id)
		jobs.Lock()
		if len(pending) >= 2 || pending[key] != nil {
			jobs.Unlock()
			s.respondError(id, -32000, "symbol index is busy; retry the request")
			return
		}
		ctx, cancel := context.WithCancel(context.Background())
		pending[key] = cancel
		jobs.Unlock()
		snapshot := &server{versionedEdits: s.versionedEdits, versions: make(map[string]*int, len(s.versions)), docs: make(map[string]string, len(s.docs)), roots: append([]string(nil), s.roots...), out: s.out, mu: s.mu}
		for uri, text := range s.docs {
			snapshot.docs[uri] = text
			snapshot.versions[uri] = s.versions[uri]
		}
		var released sync.Once
		release := func() { released.Do(func() { jobs.Lock(); delete(pending, key); jobs.Unlock() }) }
		snapshot.beforeResponse = release
		workers.Add(1)
		go func() {
			defer workers.Done()
			defer cancel()
			defer release()
			if !snapshot.semanticMacro(ctx, id, uri, pos, newName, includeDeclaration, definition) {
				if ctx.Err() != nil {
					snapshot.respondError(id, -32800, "request canceled")
					return
				}
				if definition {
					snapshot.definition(id, uri, pos)
				} else {
					snapshot.rename(id, uri, pos, *newName)
				}
			}
		}()
	}
	br := bufio.NewReader(r)
	for {
		msg, err := readMessage(br)
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}

		switch msg.Method {
		case "initialize":
			var p struct {
				RootURI               string
				InitializationOptions struct{ IncrementalSync bool }
				Capabilities          struct {
					Workspace struct {
						WorkspaceEdit struct{ DocumentChanges bool }
					}
				}
				WorkspaceFolders []struct{ URI string }
			}
			json.Unmarshal(msg.Params, &p)
			s.versionedEdits = p.Capabilities.Workspace.WorkspaceEdit.DocumentChanges
			for _, folder := range p.WorkspaceFolders {
				if path, err := uriToPath(folder.URI); err == nil {
					s.roots = append(s.roots, path)
				}
			}
			if len(s.roots) == 0 && p.RootURI != "" {
				if path, err := uriToPath(p.RootURI); err == nil {
					s.roots = append(s.roots, path)
				}
			}
			syncKind := 1
			if p.InitializationOptions.IncrementalSync {
				syncKind = 2
			}
			s.respond(msg.ID, map[string]any{
				"capabilities": map[string]any{
					"textDocumentSync":           syncKind,
					"documentFormattingProvider": true,
					"hoverProvider":              true,
					"definitionProvider":         true,
					"documentSymbolProvider":     true,
					"referencesProvider":         true,
					"renameProvider":             true,
					"completionProvider":         map[string]any{"triggerCharacters": []string{}},
					"signatureHelpProvider":      map[string]any{"triggerCharacters": []string{"(", ","}},
					"foldingRangeProvider":       true,
				},
				"serverInfo": map[string]any{"name": "quell-lsp", "version": ProtocolVersion},
			})
		case "$/cancelRequest":
			var p struct{ ID json.RawMessage }
			json.Unmarshal(msg.Params, &p)
			jobs.Lock()
			if cancel := pending[string(p.ID)]; cancel != nil {
				cancel()
			}
			jobs.Unlock()
		case "initialized":
			// no-op notification
		case "shutdown":
			cancelJobs()
			s.respond(msg.ID, nil)
		case "exit":
			return nil
		case "textDocument/didOpen":
			var p didOpenParams
			json.Unmarshal(msg.Params, &p)
			s.docs[p.TextDocument.URI] = p.TextDocument.Text
			s.versions[p.TextDocument.URI] = p.TextDocument.Version
			s.publishDiagnostics(p.TextDocument.URI, p.TextDocument.Text)
			s.refreshDependents(p.TextDocument.URI)
		case "textDocument/didChange":
			var p didChangeParams
			json.Unmarshal(msg.Params, &p)
			if len(p.ContentChanges) > 0 {
				text, ok := s.docs[p.TextDocument.URI]
				if !ok {
					break
				}
				for _, change := range p.ContentChanges {
					text, ok = applyDocumentChange(text, change.Range, change.Text)
					if !ok {
						break
					}
				}
				if !ok {
					break
				}
				s.docs[p.TextDocument.URI] = text
				s.versions[p.TextDocument.URI] = p.TextDocument.Version
				s.publishDiagnostics(p.TextDocument.URI, text)
				s.refreshDependents(p.TextDocument.URI)
			}
		case "textDocument/didClose":
			var p didCloseParams
			json.Unmarshal(msg.Params, &p)
			delete(s.docs, p.TextDocument.URI)
			delete(s.versions, p.TextDocument.URI)
			s.notify("textDocument/publishDiagnostics", map[string]any{
				"uri": p.TextDocument.URI, "diagnostics": []diagnostic{},
			})
			s.refreshDependents(p.TextDocument.URI)
		case "workspace/didChangeWatchedFiles":
			s.refreshDependents("")
		case "textDocument/formatting":
			var p formattingParams
			json.Unmarshal(msg.Params, &p)
			text, ok := s.docs[p.TextDocument.URI]
			if !ok {
				s.respond(msg.ID, []textEdit{})
				break
			}
			formatted := format.Format(text)
			if formatted == text {
				s.respond(msg.ID, []textEdit{})
				break
			}
			s.respond(msg.ID, []textEdit{{
				Range:   fullRange(text),
				NewText: formatted,
			}})
		case "textDocument/hover":
			var p textDocumentPositionParams
			json.Unmarshal(msg.Params, &p)
			s.hover(msg.ID, p.TextDocument.URI, p.Position)
		case "textDocument/completion":
			var p textDocumentPositionParams
			json.Unmarshal(msg.Params, &p)
			s.completion(msg.ID, p.TextDocument.URI)
		case "textDocument/definition":
			var p textDocumentPositionParams
			json.Unmarshal(msg.Params, &p)
			startSemantic(msg.ID, p.TextDocument.URI, p.Position, nil, true, true)
		case "textDocument/documentSymbol":
			var p formattingParams
			json.Unmarshal(msg.Params, &p)
			s.documentSymbols(msg.ID, p.TextDocument.URI)
		case "textDocument/references":
			var p struct {
				textDocumentPositionParams
				Context struct{ IncludeDeclaration bool }
			}
			json.Unmarshal(msg.Params, &p)
			startSemantic(msg.ID, p.TextDocument.URI, p.Position, nil, p.Context.IncludeDeclaration, false)
		case "textDocument/rename":
			var p renameParams
			json.Unmarshal(msg.Params, &p)
			startSemantic(msg.ID, p.TextDocument.URI, p.Position, &p.NewName, false, false)
		case "textDocument/signatureHelp":
			var p textDocumentPositionParams
			json.Unmarshal(msg.Params, &p)
			s.signatureHelp(msg.ID, p.TextDocument.URI, p.Position)
		case "textDocument/foldingRange":
			var p textDocumentPositionParams
			json.Unmarshal(msg.Params, &p)
			s.folding(msg.ID, p.TextDocument.URI)
		default:
			// Unknown request with an ID must still get a response, per spec.
			if len(msg.ID) > 0 {
				s.respondError(msg.ID, -32601, "method not found: "+msg.Method)
			}
		}
	}
}

// publishDiagnostics compiles text (target doesn't matter — only parse
// errors/warnings are used) and sends textDocument/publishDiagnostics.
func (s *server) publishDiagnostics(uri, text string) {
	var diags []diagnostic

	path, pathErr := uriToPath(uri)
	var lines []parser.SourceLine
	circ, err := parser.Parse(text)
	if pathErr == nil {
		circ, lines, err = parser.ParseDocumentWithSourceMap(path, text, s.readSource)
	}
	if err != nil {
		if d, ok := qerr.AsDiagnostic(err); ok {
			diags = append(diags, diagnosticFromMapped(d, lines))
		} else {
			diags = append(diags, diagnosticFromMessage(err.Error(), 1))
		}
	} else if host := check.Check(circ); len(host) > 0 {
		for _, d := range host {
			diags = append(diags, diagnosticFromMapped(d, lines))
		}
	} else {
		for _, warning := range circ.Warnings {
			diags = append(diags, diagnosticFromMessage(warning, 2))
		}
	}
	diags = append(diags, packageDiagnostics(uri, text, s.readSource)...)
	if diags == nil {
		diags = []diagnostic{}
	}

	s.notify("textDocument/publishDiagnostics", map[string]any{
		"uri": uri, "diagnostics": diags,
	})
}

func (s *server) readSource(path string) ([]byte, error) {
	if text, ok := s.docs[pathToURI(path)]; ok {
		return []byte(text), nil
	}
	for uri, text := range s.docs {
		if openPath, err := uriToPath(uri); err == nil && sameSourcePath(openPath, path) {
			return []byte(text), nil
		}
	}
	return os.ReadFile(path)
}

func sameSourcePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func (s *server) refreshDependents(changed string) {
	uris := make([]string, 0, len(s.docs))
	for uri := range s.docs {
		if uri != changed && (changed == "" || s.dependsOn(uri, changed, map[string]bool{})) {
			uris = append(uris, uri)
		}
	}
	sort.Strings(uris)
	for _, uri := range uris {
		s.publishDiagnostics(uri, s.docs[uri])
	}
}

func (s *server) dependsOn(uri, changed string, seen map[string]bool) bool {
	if uri == changed {
		return true
	}
	path, err := uriToPath(uri)
	if err != nil {
		return false
	}
	changedPath, err := uriToPath(changed)
	if err == nil && sameSourcePath(path, changedPath) {
		return true
	}
	if seen[uri] || len(seen) >= 256 {
		return false
	}
	seen[uri] = true
	body, err := s.readSource(path)
	if err != nil {
		return false
	}
	for _, target := range importTargets(uri, string(body)) {
		if s.dependsOn(pathToURI(target), changed, seen) {
			return true
		}
	}
	return false
}

var lineRe = regexp.MustCompile(`^line (\d+): (.*)$`)

// diagnosticFromMessage extracts a 1-indexed line number from Quell's
// standard "line N: ..." message prefix (used by both parser.Parse errors
// and line-scoped Circuit.Warnings), falling back to line 1 for
// circuit-level warnings that have no specific line (e.g. "no MEASURE
// instruction..."). severity: 1 = Error, 2 = Warning (LSP DiagnosticSeverity).
func diagnosticFromMessage(msg string, severity int) diagnostic {
	line := 1
	text := msg
	if m := lineRe.FindStringSubmatch(msg); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil {
			line = n
		}
		text = m[2]
	}
	return diagnostic{
		Range:    lineRange(line),
		Severity: severity,
		Source:   "quell",
		Message:  text,
	}
}

func diagnosticFromMapped(d qerr.Diagnostic, lines []parser.SourceLine) diagnostic {
	result := diagnosticFromStructured(d)
	if d.Line < 1 || d.Line > len(lines) {
		return result
	}
	start := lines[d.Line-1]
	if start.Path == "" {
		return result
	}
	end := start
	if d.EndLine >= 1 && d.EndLine <= len(lines) && lines[d.EndLine-1].Path == start.Path {
		end = lines[d.EndLine-1]
	}
	positionFor := func(line parser.SourceLine, col int) position {
		indent := len(line.Text) - len(strings.TrimLeft(line.Text, " \t"))
		offset := min(len(line.Text), indent+max(0, col-1))
		return position{Line: line.Line - 1, Character: len(utf16.Encode([]rune(line.Text[:offset])))}
	}
	result.Range = lspRange{Start: positionFor(start, d.Column), End: positionFor(end, d.EndColumn)}
	if start.RootImportLine > 0 {
		result.Related = []relatedDiagnostic{{Location: location{URI: pathToURI(start.Path), Range: result.Range}, Message: d.Message}}
		result.Range = lineRange(start.RootImportLine)
	}
	return result
}

func diagnosticFromStructured(d qerr.Diagnostic) diagnostic {
	sev := 1
	if d.Severity == qerr.SeverityWarning {
		sev = 2
	}
	return diagnostic{
		Range:    spanRange(d.Line, d.Column, d.EndColumn),
		Severity: sev,
		Source:   "quell",
		Code:     d.Code,
		Message:  d.Message,
	}
}

func spanRange(line, col, endCol int) lspRange {
	if line < 1 {
		line = 1
	}
	if col < 1 {
		col = 1
	}
	if endCol < col {
		endCol = col + 1
	}
	return lspRange{
		Start: position{Line: line - 1, Character: col - 1},
		End:   position{Line: line - 1, Character: endCol - 1},
	}
}

// ─── LSP types (the minimal subset this server needs) ───────────────────

type position struct {
	Line      int `json:"line"`      // 0-indexed, per LSP spec
	Character int `json:"character"` // 0-indexed UTF-16 code unit offset
}

type lspRange struct {
	Start position `json:"start"`
	End   position `json:"end"`
}

type relatedDiagnostic struct {
	Location location `json:"location"`
	Message  string   `json:"message"`
}

type diagnostic struct {
	Related  []relatedDiagnostic `json:"relatedInformation,omitempty"`
	Range    lspRange            `json:"range"`
	Severity int                 `json:"severity"`
	Source   string              `json:"source"`
	Code     string              `json:"code,omitempty"`
	Message  string              `json:"message"`
}

type textEdit struct {
	Range   lspRange `json:"range"`
	NewText string   `json:"newText"`
}

type textDocumentIdentifier struct {
	URI string `json:"uri"`
}

type textDocumentItem struct {
	Version *int   `json:"version"`
	URI     string `json:"uri"`
	Text    string `json:"text"`
}

type didOpenParams struct {
	TextDocument textDocumentItem `json:"textDocument"`
}

type didChangeParams struct {
	TextDocument   textDocumentItem `json:"textDocument"`
	ContentChanges []struct {
		Text  string    `json:"text"`
		Range *lspRange `json:"range"`
	} `json:"contentChanges"`
}

type didCloseParams struct {
	TextDocument textDocumentIdentifier `json:"textDocument"`
}

type formattingParams struct {
	TextDocument textDocumentIdentifier `json:"textDocument"`
}

type textDocumentPositionParams struct {
	TextDocument textDocumentIdentifier `json:"textDocument"`
	Position     position               `json:"position"`
}

type renameParams struct {
	TextDocument textDocumentIdentifier `json:"textDocument"`
	Position     position               `json:"position"`
	NewName      string                 `json:"newName"`
}

type markupContent struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

type hoverResult struct {
	Contents markupContent `json:"contents"`
}

// completionItem — Kind 3 = Function (LSP CompletionItemKind), used for
// both built-in gates and macros since Quell has no separate "keyword"
// visual distinction worth the extra complexity here. InsertTextFormat 2 =
// Snippet (tab stops like ${1:q0}); omitted (0) means plain text.
type completionItem struct {
	Label            string `json:"label"`
	Kind             int    `json:"kind"`
	Detail           string `json:"detail,omitempty"`
	Documentation    string `json:"documentation,omitempty"`
	InsertText       string `json:"insertText,omitempty"`
	InsertTextFormat int    `json:"insertTextFormat,omitempty"`
}

type location struct {
	URI   string   `json:"uri"`
	Range lspRange `json:"range"`
}

type workspaceEdit struct {
	Changes map[string][]textEdit `json:"changes"`
}

// lineRange spans an entire 1-indexed source line, converted to LSP's
// 0-indexed line numbers.
func lineRange(line1Indexed int) lspRange {
	l := line1Indexed - 1
	if l < 0 {
		l = 0
	}
	return lspRange{Start: position{Line: l, Character: 0}, End: position{Line: l, Character: 1 << 20}}
}

// fullRange spans an entire document, for a whole-document formatting edit.
func fullRange(text string) lspRange {
	lines := strings.Count(text, "\n") + 1
	return lspRange{
		Start: position{Line: 0, Character: 0},
		End:   position{Line: lines, Character: 0},
	}
}

// ─── transport ────────────────────────────────────────────────────────

func readMessage(br *bufio.Reader) (*rpcMessage, error) {
	contentLength := -1
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break // end of headers
		}
		if strings.HasPrefix(line, "Content-Length:") {
			n, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "Content-Length:")))
			if err != nil {
				return nil, fmt.Errorf("invalid Content-Length header: %w", err)
			}
			contentLength = n
		}
	}
	if contentLength < 0 {
		return nil, fmt.Errorf("missing Content-Length header")
	}

	body := make([]byte, contentLength)
	if _, err := io.ReadFull(br, body); err != nil {
		return nil, err
	}

	var msg rpcMessage
	if err := json.Unmarshal(body, &msg); err != nil {
		return nil, fmt.Errorf("invalid JSON-RPC message: %w", err)
	}
	return &msg, nil
}

func (s *server) write(v any) {
	body, _ := json.Marshal(v)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.beforeResponse != nil {
		s.beforeResponse()
	}
	fmt.Fprintf(s.out, "Content-Length: %d\r\n\r\n", len(body))
	s.out.Write(body)
}

// respond always includes a "result" key, even for a nil result (e.g.
// shutdown's success response, per spec, must send result: null — not omit
// the field). rpcMessage's Result field can't do this: encoding/json's
// omitempty treats a nil `any` as empty and drops the key entirely, so the
// response is built as a map here instead, where every key we set is
// always emitted.
func (s *server) respond(id json.RawMessage, result any) {
	s.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (s *server) respondError(id json.RawMessage, code int, message string) {
	s.write(rpcMessage{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: message}})
}

func (s *server) notify(method string, params any) {
	body, _ := json.Marshal(struct {
		JSONRPC string `json:"jsonrpc"`
		Method  string `json:"method"`
		Params  any    `json:"params"`
	}{"2.0", method, params})
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.beforeResponse != nil {
		s.beforeResponse()
	}
	fmt.Fprintf(s.out, "Content-Length: %d\r\n\r\n", len(body))
	s.out.Write(body)
}
