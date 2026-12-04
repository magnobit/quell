"""Replay the bundled, trusted notebook code cells in the installed SDK environment."""
import json
from pathlib import Path

for notebook in sorted(Path(__file__).with_name("notebooks").glob("*.ipynb")):
    scope = {"__name__": "__main__"}
    for index, cell in enumerate(json.loads(notebook.read_text(encoding="utf-8"))["cells"]):
        if cell["cell_type"] == "code":
            exec(compile("".join(cell["source"]), f"{notebook.name}:{index + 1}", "exec"), scope)
    print(f"PASS {notebook.name}")
