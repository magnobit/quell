package lsp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSemanticMacroWorkspace(t *testing.T) {
	root := t.TempDir()
	put := func(name, body string) string {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		return pathToURI(path)
	}
	lib := put("lib.quell", "gate pair a b {\nH a\nCNOT a b\n}\n")
	main := put("main.quell", "import \"./lib.quell\"\npair 0 1\nMEASURE\n")
	other := put("other.quell", "gate pair a b {\nX a\n}\npair 0 1\nMEASURE\n")
	c := startServer(t)
	c.send(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"rootUri": pathToURI(root)}})
	c.openDoc(main, "import \"./lib.quell\"\npair 1 0 // 🧪 pair\nMEASURE\n")
	request := func(method, name string) map[string]any {
		return c.send(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "textDocument/" + method,
			"params": map[string]any{"textDocument": map[string]any{"uri": main}, "position": map[string]any{"line": 1, "character": 2}, "newName": name, "context": map[string]any{"includeDeclaration": true}}})
	}
	resp := request("references", "")
	if refs, _ := resp["result"].([]any); len(refs) != 2 {
		t.Fatalf("references: %v", resp)
	}
	resp = request("rename", "entangle")
	result, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("rename: %v", resp)
	}
	changes := result["changes"].(map[string]any)
	if len(changes) != 2 || changes[lib] == nil || changes[main] == nil || changes[other] != nil {
		t.Fatalf("rename edits: %v", changes)
	}
	for _, reserved := range []string{"H", "PARAM", "bad-name"} {
		if reply := request("rename", reserved); reply["error"] == nil {
			t.Fatalf("accepted %s: %v", reserved, reply)
		}
	}
	put("dependent.quell", "import \"./lib.quell\"\ngate entangle a b {\nX a\n}\npair 0 1\nMEASURE\n")
	if reply := request("rename", "entangle"); reply["error"] == nil {
		t.Fatalf("accepted conflict: %v", reply)
	}
	if err := os.Remove(filepath.Join(root, "dependent.quell")); err != nil {
		t.Fatal(err)
	}
	if reply := request("rename", "entangle"); reply["error"] != nil {
		t.Fatalf("deleted conflict still indexed: %v", reply)
	}
}

func TestSemanticIndexPreCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := server{docs: map[string]string{}}
	_, err := s.macroSnapshot(ctx, pathToURI(filepath.Join(t.TempDir(), "file.quell")), nil)
	if err == nil || !strings.Contains(err.Error(), "context canceled") {
		t.Fatalf("got %v", err)
	}
}

func TestSemanticLexicalRename(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "scope.quell")
	src := "fn value(input: int) -> int {\n  let x: int = input\n  if input > 0 {\n    let x: int = 2\n    println(\"🧪\", x)\n  }\n  return x\n}\nlet result: int = value(1)\nH 0\nMEASURE\n"
	uri := pathToURI(path)
	c := startServer(t)
	c.openDoc(uri, src)
	request := func(line, col int, name string) map[string]any {
		return c.send(map[string]any{"jsonrpc": "2.0", "id": 7, "method": "textDocument/rename", "params": map[string]any{"textDocument": map[string]any{"uri": uri}, "position": map[string]any{"line": line, "character": col}, "newName": name}})
	}
	assertLines := func(reply map[string]any, want ...int) {
		t.Helper()
		result, ok := reply["result"].(map[string]any)
		if !ok {
			t.Fatalf("rename failed: %v", reply)
		}
		edits := result["changes"].(map[string]any)[uri].([]any)
		if len(edits) != len(want) {
			t.Fatalf("edits: %v", edits)
		}
		for i, item := range edits {
			start := item.(map[string]any)["range"].(map[string]any)["start"].(map[string]any)
			if int(start["line"].(float64)) != want[i] {
				t.Fatalf("edits: %v", edits)
			}
			if want[i] == 4 && int(start["character"].(float64)) != 18 {
				t.Fatalf("UTF-16 span: %v", start)
			}
		}
	}
	assertLines(request(3, 8, "inner"), 3, 4)
	assertLines(request(1, 6, "outer"), 1, 6)
	assertLines(request(0, 9, "argument"), 0, 1, 2)
	assertLines(request(0, 3, "calculate"), 0, 8)
	if reply := request(3, 8, "bad-name"); reply["error"] == nil {
		t.Fatalf("invalid identifier: %v", reply)
	}
	if reply := request(1, 6, "input"); reply["error"] == nil {
		t.Fatalf("accepted duplicate binding: %v", reply)
	}
}
func TestSemanticImportedHostFunction(t *testing.T) {
	root := t.TempDir()
	libPath, mainPath := filepath.Join(root, "lib.quell"), filepath.Join(root, "main.quell")
	// Disk has stale function names. Both editor buffers are authoritative.
	if err := os.WriteFile(libPath, []byte("H 0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mainPath, []byte("H 0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	lib, main := pathToURI(libPath), pathToURI(mainPath)
	c := startServer(t)
	c.openDoc(lib, "fn calculate(x: int) -> int {\n  return x\n}\n")
	c.openDoc(main, "import \"./lib.quell\"\nlet answer: int = calculate(4)\nH 0\nMEASURE\n")
	params := map[string]any{"textDocument": map[string]any{"uri": main}, "position": map[string]any{"line": 1, "character": 20}, "newName": "compute", "context": map[string]any{"includeDeclaration": true}}
	refs := c.send(map[string]any{"jsonrpc": "2.0", "id": 9, "method": "textDocument/references", "params": params})
	if locations, _ := refs["result"].([]any); len(locations) != 2 {
		t.Fatalf("references: %v", refs)
	}
	reply := c.send(map[string]any{"jsonrpc": "2.0", "id": 9, "method": "textDocument/rename", "params": params})
	result, ok := reply["result"].(map[string]any)
	if !ok {
		t.Fatalf("rename: %v", reply)
	}
	changes := result["changes"].(map[string]any)
	if len(changes) != 2 || changes[lib] == nil || changes[main] == nil {
		t.Fatalf("edits: %v", changes)
	}
}

func TestSemanticRenameRejectsCapture(t *testing.T) {
	uri := pathToURI(filepath.Join(t.TempDir(), "capture.quell"))
	c := startServer(t)
	c.openDoc(uri, "fn example(outer: int) -> int {\n  let result: int = if outer > 0 {\n    let inner: int = 2\n    outer + inner\n  } else {\n    outer\n  }\n  return result\n}\nH 0\nMEASURE\n")
	reply := c.send(map[string]any{"jsonrpc": "2.0", "id": 10, "method": "textDocument/rename", "params": map[string]any{"textDocument": map[string]any{"uri": uri}, "position": map[string]any{"line": 2, "character": 9}, "newName": "outer"}})
	failure, ok := reply["error"].(map[string]any)
	if !ok || !strings.Contains(failure["message"].(string), "would change symbol binding") {
		t.Fatalf("expected capture rejection: %v", reply)
	}
}

func TestSemanticInlineVersionedRename(t *testing.T) {
	uri := pathToURI(filepath.Join(t.TempDir(), "inline.quell"))
	c := startServer(t)
	c.send(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{
		"capabilities": map[string]any{"workspace": map[string]any{"workspaceEdit": map[string]any{"documentChanges": true}}},
	}})
	writeMsg(c.w, map[string]any{"jsonrpc": "2.0", "method": "textDocument/didOpen", "params": map[string]any{"textDocument": map[string]any{
		"uri": uri, "version": 17, "text": "fn echo(value: int) -> int { return value }\nH 0\nMEASURE\n",
	}}})
	readMsg(c.br)
	reply := c.send(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "textDocument/rename", "params": map[string]any{
		"textDocument": map[string]any{"uri": uri}, "position": map[string]any{"line": 0, "character": 9}, "newName": "parameter",
	}})
	result, ok := reply["result"].(map[string]any)
	if !ok {
		t.Fatalf("rename: %v", reply)
	}
	edit := result["documentChanges"].([]any)[0].(map[string]any)
	if edit["textDocument"].(map[string]any)["version"] != float64(17) || len(edit["edits"].([]any)) != 2 {
		t.Fatalf("edit: %v", edit)
	}
}

func TestIncrementalChangeUTF16(t *testing.T) {
	text := "println(\"🧪\", before)\r\nMEASURE\r\n"
	span := lspRange{Start: position{Line: 0, Character: 14}, End: position{Line: 0, Character: 20}}
	got, ok := applyDocumentChange(text, &span, "after")
	if !ok || got != "println(\"🧪\", after)\r\nMEASURE\r\n" {
		t.Fatalf("got %q (%v)", got, ok)
	}
	span.Start.Character = 10
	if _, ok := applyDocumentChange(text, &span, ""); ok {
		t.Fatal("accepted an edit inside a surrogate pair")
	}
}

func TestSemanticQuantumCrossFileRename(t *testing.T) {
	root := t.TempDir()
	libPath, mainPath := filepath.Join(root, "lib.quell"), filepath.Join(root, "main.quell")
	for _, path := range []string{libPath, mainPath} {
		if err := os.WriteFile(path, []byte("H 0\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	lib, main := pathToURI(libPath), pathToURI(mainPath)
	c := startServer(t)
	c.openDoc(lib, "quantum fn prepare(q: qubit) { X q }\r\nquantum fn helper(q: qubit) { adjoint prepare q; prepare q }\r\n")
	c.openDoc(main, "import \"./lib.quell\"\r\nfn prepare(n: int) -> int { return n }\r\nlet host: int = prepare(2)\r\nprepare 0\r\nhelper 0\r\nMEASURE\r\n")
	request := func(method, name string) map[string]any {
		return c.send(map[string]any{"jsonrpc": "2.0", "id": 12, "method": "textDocument/" + method, "params": map[string]any{
			"textDocument": map[string]any{"uri": main}, "position": map[string]any{"line": 3, "character": 2},
			"newName": name, "context": map[string]any{"includeDeclaration": true},
		}})
	}
	if reply := request("references", ""); len(reply["result"].([]any)) != 4 {
		t.Fatalf("refs: %v", reply)
	}
	reply := request("rename", "initializeQubit")
	result, ok := reply["result"].(map[string]any)
	if !ok {
		t.Fatalf("rename: %v", reply)
	}
	changes := result["changes"].(map[string]any)
	if len(changes[main].([]any)) != 1 || len(changes[lib].([]any)) != 3 {
		t.Fatalf("edits: %v", changes)
	}
	for _, name := range []string{"helper", "bad-name", "H"} {
		if response := request("rename", name); response["error"] == nil {
			t.Fatalf("accepted %s: %v", name, response)
		}
	}
}

func TestSemanticMultilineCondition(t *testing.T) {
	uri := pathToURI(filepath.Join(t.TempDir(), "condition.quell"))
	c := startServer(t)
	c.openDoc(uri, "fn choose(value: int) -> int {\r\n  let result: int = if\r\n    value > 0 {\r\n      value\r\n    } else {\r\n      0\r\n    }\r\n  return result\r\n}\r\nH 0\r\n")
	reply := c.send(map[string]any{"jsonrpc": "2.0", "id": 13, "method": "textDocument/rename", "params": map[string]any{
		"textDocument": map[string]any{"uri": uri}, "position": map[string]any{"line": 2, "character": 5}, "newName": "argument",
	}})
	result, ok := reply["result"].(map[string]any)
	if !ok {
		t.Fatalf("rename: %v", reply)
	}
	edits := result["changes"].(map[string]any)[uri].([]any)
	if len(edits) != 3 {
		t.Fatalf("edits: %v", edits)
	}
	for i, want := range []int{0, 2, 3} {
		start := edits[i].(map[string]any)["range"].(map[string]any)["start"].(map[string]any)
		if start["line"] != float64(want) {
			t.Fatalf("range: %v", start)
		}
	}
}

func TestImportedDiagnosticUsesPhysicalUTF16Range(t *testing.T) {
	root := t.TempDir()
	libPath := filepath.Join(root, "lib.quell")
	if err := os.WriteFile(libPath, []byte("H 0\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c := startServer(t)
	c.openDoc(pathToURI(libPath), "fn show() -> int {\r\n  println(\"🧪\", unknown)\r\n  return 0\r\n}\r\n")
	main := pathToURI(filepath.Join(root, "main.quell"))
	writeMsg(c.w, map[string]any{"jsonrpc": "2.0", "method": "textDocument/didOpen", "params": map[string]any{"textDocument": map[string]any{"uri": main, "text": "// lead\r\nimport \"./lib.quell\"\r\nH 0\r\n"}}})
	note := readMsg(c.br)
	items := note["params"].(map[string]any)["diagnostics"].([]any)
	for _, raw := range items {
		item := raw.(map[string]any)
		related, ok := item["relatedInformation"].([]any)
		if !ok {
			continue
		}
		where := related[0].(map[string]any)["location"].(map[string]any)
		start := where["range"].(map[string]any)["start"].(map[string]any)
		if where["uri"] != pathToURI(libPath) || start["line"] != float64(1) || start["character"] != float64(16) {
			t.Fatalf("related range: %v", where)
		}
		return
	}
	t.Fatalf("missing related source: %v", items)
}

func TestSemanticQuantumLibraryOnly(t *testing.T) {
	uri := pathToURI(filepath.Join(t.TempDir(), "lib.quell"))
	c := startServer(t)
	c.openDoc(uri, "quantum fn unit(q: qubit) { X q }\nquantum fn child(q: qubit) { unit q }\n")
	reply := c.send(map[string]any{"jsonrpc": "2.0", "id": 14, "method": "textDocument/rename", "params": map[string]any{
		"textDocument": map[string]any{"uri": uri}, "position": map[string]any{"line": 0, "character": 12}, "newName": "unitary",
	}})
	result, ok := reply["result"].(map[string]any)
	if !ok || len(result["changes"].(map[string]any)[uri].([]any)) != 2 {
		t.Fatalf("rename: %v", reply)
	}
}
