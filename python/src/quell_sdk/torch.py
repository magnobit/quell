"""PyTorch integration: a Quell circuit as a differentiable layer.

    from quell_sdk.torch import QuantumLayer
    layer = QuantumLayer(source, observables=["z0", "z1"],
                         inputs=["x0", "x1"], weights=["w0", "w1", "w2"])
    y = layer(x)          # x: [batch, 2] -> y: [batch, 2]
    y.sum().backward()    # gradients flow to x and to layer.weights

The forward pass evaluates exact noiseless expectation values for the whole
batch in one call to the local Quell runtime (parallel on the CPU). When a
gradient is needed, the same call returns the Jacobian (parameter-shift where
it applies, otherwise the method you choose), and backward contracts it with
the incoming gradient. Requires `pip install magnobit-quell-sdk[torch]`.
"""
from __future__ import annotations

import math
from typing import Any, Sequence

import torch

from . import Circuit, InvalidInput, Program, QuellClient, client as _default_client

__all__ = ["QuantumFunction", "QuantumLayer", "quantum_kernel"]


def _evaluate(cl: QuellClient, source: str, observables: list[str], names: list[str],
              rows: list[list[float]], gradient: bool, method: str, engine: str | None) -> dict[str, Any]:
    if engine:  # CUDA-Q: parameter-shift over all parameters
        return cl.observe_batch(source, observables, rows, names=names, gradient=gradient, engine=engine)
    return cl.observe_batch(source, observables, rows, names=names, gradient=gradient,
                            method=method, wrt=names if gradient else None)


class QuantumFunction(torch.autograd.Function):
    """y[b, k] = <observable_k>(inputs[b], weights). Use QuantumLayer unless you
    need the function form."""

    @staticmethod
    def forward(ctx: Any, inputs: torch.Tensor, weights: torch.Tensor, spec: dict[str, Any]) -> torch.Tensor:
        cl, source = spec["client"], spec["source"]
        in_names, w_names, obs = spec["inputs"], spec["weights"], spec["observables"]
        names = list(in_names) + list(w_names)
        x = inputs.detach().to(torch.float64).cpu()
        w = weights.detach().to(torch.float64).cpu()
        rows = torch.cat([x, w.expand(x.shape[0], -1)], dim=1).tolist()
        need = inputs.requires_grad or weights.requires_grad
        data = _evaluate(cl, source, obs, names, rows, need, spec["method"], spec.get("engine"))
        out = torch.tensor(data["values"], dtype=inputs.dtype, device=inputs.device)
        if need:
            # jac[b, k, j] = d y[b, k] / d names[j]
            jac = torch.tensor([[[g.get(n, 0.0) for n in names] for g in row] for row in data["gradients"]],
                               dtype=inputs.dtype, device=inputs.device)
            ctx.save_for_backward(jac)
            ctx.n_in = len(in_names)
        return out

    @staticmethod
    def backward(ctx: Any, grad_out: torch.Tensor) -> tuple[torch.Tensor | None, torch.Tensor | None, None]:
        (jac,) = ctx.saved_tensors
        n = ctx.n_in
        g = torch.einsum("bk,bkj->bj", grad_out, jac)
        g_in = g[:, :n] if ctx.needs_input_grad[0] else None
        g_w = g[:, n:].sum(dim=0) if ctx.needs_input_grad[1] else None
        return g_in, g_w, None


class QuantumLayer(torch.nn.Module):
    """A parameterised Quell circuit as a torch layer.

    source: Quell source (or Program / Circuit) declaring the PARAMs below.
    observables: names of OBSERVABLE lines; one output column each.
    inputs: PARAM names fed from the input tensor's columns, in order.
    weights: PARAM names trained as this layer's parameters.
    method: gradient rule (auto, parameter-shift, adjoint, finite-difference).
    engine: None for Quell's exact CPU engine, or "cudaq:<target>" (for example
        "cudaq:nvidia" on a GPU, "cudaq:qpp-cpu" without one).
    """

    def __init__(self, source: str | Program | Circuit, observables: Sequence[str], inputs: Sequence[str],
                 weights: Sequence[str] = (), *, init: torch.Tensor | None = None, method: str = "auto",
                 engine: str | None = None, client: QuellClient | None = None):
        super().__init__()
        if not observables:
            raise InvalidInput("QuantumLayer needs at least one observable")
        overlap = set(inputs) & set(weights)
        if overlap:
            raise InvalidInput(f"parameters {sorted(overlap)} are both inputs and weights")
        self.client = client or _default_client()
        self.source = QuellClient._source(source)
        self.observables = list(observables)
        self.input_names = list(inputs)
        self.weight_names = list(weights)
        self.method = method
        self.engine = engine
        if init is None:
            init = torch.rand(len(self.weight_names), dtype=torch.float64) * 2 * math.pi
        if init.shape != (len(self.weight_names),):
            raise InvalidInput(f"init must have shape ({len(self.weight_names)},)")
        self.weights = torch.nn.Parameter(init.clone().to(torch.float64))

    def forward(self, x: torch.Tensor) -> torch.Tensor:
        single = x.dim() == 1
        if single:
            x = x.unsqueeze(0)
        if x.dim() != 2 or x.shape[1] != len(self.input_names):
            raise InvalidInput(f"expected input of shape [batch, {len(self.input_names)}], got {list(x.shape)}")
        spec = dict(client=self.client, source=self.source, observables=self.observables,
                    inputs=self.input_names, weights=self.weight_names, method=self.method, engine=self.engine)
        y = QuantumFunction.apply(x, self.weights.to(x.dtype), spec)
        return y.squeeze(0) if single else y

    def extra_repr(self) -> str:
        return f"inputs={self.input_names}, weights={self.weight_names}, observables={self.observables}"


def quantum_kernel(source: str | Program | Circuit, x: torch.Tensor, y: torch.Tensor | None = None, *,
                   names: Sequence[str], client: QuellClient | None = None) -> torch.Tensor:
    """Fidelity kernel |<psi(x_i)|psi(y_j)>|^2 as a tensor (no gradient)."""
    cl = client or _default_client()
    k = cl.kernel(source, x.detach().cpu().tolist(), None if y is None else y.detach().cpu().tolist(),
                  names=list(names))
    return torch.tensor(k, dtype=x.dtype)
