# Local application examples

Run Quell commands against the Stage 3 core candidate. No provider credentials are needed.

- Multi-module: from multi-module, run quell check ., quell run . --backend local, and quell test ./....
- VQE: quell vqe vqe/main.quell --param theta=0.4 --max-evaluations 100 --json. Expected minimum: -1.
- QAOA: quell vqe qaoa/main.quell --param gamma1=0.6 --param beta1=-0.5 --param gamma2=0.3 --param beta2=0.3 --json. Expected shifted triangle objective: -0.5.
- Go host: from the repository root, go run ./examples/apps/go-host.
- Python host: python examples/apps/python-host/main.py /absolute/path/to/quell. This uses the versioned JSON CLI boundary.
