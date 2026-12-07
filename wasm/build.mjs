// Build the WebAssembly package into wasm/dist (works on Windows, macOS, Linux).
//   node wasm/build.mjs
import { execFileSync } from "node:child_process";
import { copyFileSync, existsSync, mkdirSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const repo = dirname(here);
const dist = join(here, "dist");
mkdirSync(dist, { recursive: true });
execFileSync("go", ["build", "-trimpath", "-ldflags=-s -w", "-o", join(dist, "quell.wasm"), "./wasm"], {
  cwd: repo, stdio: "inherit", env: { ...process.env, GOOS: "js", GOARCH: "wasm" },
});
const goroot = execFileSync("go", ["env", "GOROOT"], { encoding: "utf8" }).trim();
const exec = [join(goroot, "lib", "wasm", "wasm_exec.js"), join(goroot, "misc", "wasm", "wasm_exec.js")].find(existsSync);
if (!exec) throw new Error("wasm_exec.js not found in GOROOT");
copyFileSync(exec, join(dist, "wasm_exec.js"));
for (const f of ["quell.mjs", "package.json", "README.md", "index.html"]) copyFileSync(join(here, f), join(dist, f));
console.log("built", dist);
