package engine

import (
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

func TestPythonWarningsDoNotCorruptJSON(t *testing.T) {
	if _, e := exec.LookPath("python"); e != nil {
		if _, e = exec.LookPath("python3"); e != nil {
			t.Skip("Python unavailable")
		}
	}
	raw, e := pythonStdin(context.Background(), "import sys,json; print('warning on stderr',file=sys.stderr); print(json.dumps({'ok':True}))", nil)
	if e != nil {
		t.Fatal(e)
	}
	var output map[string]bool
	if e = json.Unmarshal(raw, &output); e != nil || !output["ok"] {
		t.Fatal(string(raw), e)
	}
	raw, e = pythonStdin(context.Background(), "import sys; print('actionable failure',file=sys.stderr); sys.exit(2)", nil)
	if e == nil || !strings.Contains(string(raw), "actionable failure") {
		t.Fatal("lost failure diagnostic", e, string(raw))
	}
}
