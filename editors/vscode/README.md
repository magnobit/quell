# Quell Local

Install the canonical Quell binary and add it to PATH, or configure quell.executable as an absolute path in user settings. Open a trusted workspace and a .quell document to start diagnostics. Highlighting works without the executable. Commands explicitly run the local toolchain. Run Current Quell File selects the local CPU backend. Use the standard Format Document command for LSP formatting. Restart the language server after changing the executable. No web service or provider is required.

Build with npm ci and npm run build. Package the VSIX locally. No debugger is advertised.
