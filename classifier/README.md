# Lelu injection classifier

Runs an open-weight prompt-injection model (Meta's Prompt Guard 2 22M by
default) for the engine's `http` injection backend, so the engine can catch
paraphrased injections its heuristics miss without sending text off your
network.

```bash
docker compose --profile classifier up   # from the repository root
```

Set `LELU_INJECTION_DETECTORS=heuristic,http` and
`LELU_INJECTION_HTTP_URL=http://classifier:8090/classify` on the engine.
Setup, measured results, latency and model choice are in
[docs/INJECTION_CLASSIFIER.md](../docs/INJECTION_CLASSIFIER.md).

| File | What it is |
|---|---|
| `server.py` | The HTTP service (standard library, numpy, onnxruntime, tokenizers) |
| `fetch_model.py` | Downloads a model, exporting it to ONNX if it has no export |
| `Dockerfile` | Fetches the model at build time; the runtime image has no PyTorch |
| `test_server.py` | `python -m unittest test_server` (no model needed) |
