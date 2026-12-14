package engine

import (
	"context"
	"encoding/json"
	"fmt"
)

// CPUEnvironment records the active declared Python dependency closure and
// distribution RECORD identities. It observes metadata, never installs code.
// RECORD hashes are package-manifest identities, not payload/signature audits.
func CPUEnvironment(ctx context.Context, name string) (map[string]string, error) {
	var roots []string
	switch name {
	case DensityMatrix:
		// Native Go engine: no Python dependency closure to record.
		return map[string]string{"engine": densityImplementation, "version": densityVersion, "python": "not used"}, nil
	case TensorNetwork:
		// Native Go engine: no Python dependency closure to record.
		return map[string]string{"engine": tensorImplementation, "version": tensorVersion, "python": "not used"}, nil
	case CUDAQ:
		roots = []string{"cudaq", "cudaq-core", "cuda-quantum-cu12", "cuda-quantum-cu13"}
	default:
		return nil, fmt.Errorf("no Python dependency closure for %s", name)
	}
	payload, _ := json.Marshal(roots)
	script := `import sys,json,hashlib,importlib.metadata as m
from packaging.requirements import Requirement
roots=json.load(sys.stdin)
pending=[(name, '') for name in roots]+[('packaging','')]
seen=set()
result={'python_isolated':str(sys.flags.isolated),'python':sys.version,'scope':'declared active requirements and RECORD metadata; payload files not independently audited'}
while pending:
 name,extra=pending.pop()
 key=name.lower().replace('_','-').replace('.','-')
 if (key,extra) in seen: continue
 seen.add((key,extra))
 if len(seen)>512: raise RuntimeError('Python dependency closure exceeds 512 entries')
 try: dist=m.distribution(name)
 except m.PackageNotFoundError:
  result[key]='MISSING'
  continue
 record=dist.read_text('RECORD') or ''
 result[key]=dist.version+'#record-sha256:'+hashlib.sha256(record.encode()).hexdigest()
 for text in dist.requires or []:
  req=Requirement(text)
  if req.marker is None or req.marker.evaluate({'extra':extra}):
   pending.append((req.name,''))
   pending.extend((req.name,child) for child in req.extras)
print(json.dumps(result,sort_keys=True))
`
	raw, e := pythonStdin(ctx, script, payload)
	if e != nil {
		return nil, fmt.Errorf("Python dependency identity: %w: %s", e, raw)
	}
	var environment map[string]string
	if e = json.Unmarshal(raw, &environment); e != nil {
		return nil, e
	}
	if environment["python"] == "" {
		return nil, fmt.Errorf("missing Python identity")
	}
	return environment, ctx.Err()
}
