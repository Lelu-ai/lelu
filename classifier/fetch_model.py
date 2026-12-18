"""Download a Hugging Face text-classification model into a folder the
classifier serves: model.onnx, tokenizer.json, config.json and MODEL (the
repo name).

    python fetch_model.py <repo> <out_dir>

A repo that ships an ONNX export, at its root (the default,
gravitee-io/Llama-Prompt-Guard-2-22M-onnx) or under onnx/
(protectai/deberta-v3-base-prompt-injection-v2), needs only huggingface_hub.
Any other, such as meta-llama/Llama-Prompt-Guard-2-22M, is exported to ONNX
here, which needs `pip install "optimum[onnxruntime]"` and PyTorch. Gated
repos (Meta's own Prompt Guard repos are) read a token from HF_TOKEN or the
file named by HF_TOKEN_FILE. The repo's LICENSE and NOTICE are copied along.
"""

from __future__ import annotations

import os
import shutil
import sys
from pathlib import Path

from huggingface_hub import list_repo_files, snapshot_download

NEEDED = ("model.onnx", "tokenizer.json", "config.json")
# Exit status when the repo must be exported and optimum is missing, so the
# Dockerfile can install it and run again.
EXIT_NEEDS_EXPORT = 3


def token() -> str | None:
    path = os.environ.get("HF_TOKEN_FILE", "").strip()
    if path and Path(path).is_file():
        t = Path(path).read_text().strip()
        if t:
            return t
    return os.environ.get("HF_TOKEN", "").strip() or None


def main() -> None:
    if len(sys.argv) != 3:
        raise SystemExit(__doc__)
    repo, out = sys.argv[1], Path(sys.argv[2])
    out.mkdir(parents=True, exist_ok=True)
    tok = token()
    files = set(list_repo_files(repo, token=tok))

    # The ONNX export sits under onnx/ (protectai) or at the root
    # (gravitee-io's Prompt Guard 2 exports); config.json and tokenizer.json
    # may sit at the root next to onnx/model.onnx.
    def find(name: str) -> str | None:
        for cand in (f"onnx/{name}", name):
            if cand in files:
                return cand
        return None

    found = {n: find(n) for n in NEEDED}
    if all(found.values()):
        extra = [f for f in ("LICENSE", "NOTICE") if f in files]
        src = Path(snapshot_download(repo, allow_patterns=[*found.values(), *extra], token=tok))
        for n, rel in found.items():
            shutil.copyfile(src / rel, out / n)
        for f in extra:
            shutil.copyfile(src / f, out / f)
    else:
        try:
            from optimum.onnxruntime import ORTModelForSequenceClassification
            from transformers import AutoTokenizer
        except ImportError:
            print(f"{repo} has no ONNX export: install optimum[onnxruntime] and torch to export it", file=sys.stderr)
            raise SystemExit(EXIT_NEEDS_EXPORT)
        model = ORTModelForSequenceClassification.from_pretrained(repo, export=True, token=tok)
        model.save_pretrained(out)
        AutoTokenizer.from_pretrained(repo, token=tok).save_pretrained(out)
        missing = [n for n in NEEDED if not (out / n).exists()]
        if missing:
            raise SystemExit(f"export of {repo} did not produce {missing}")
    (out / "MODEL").write_text(repo + "\n")
    print(f"{repo} -> {out}")


if __name__ == "__main__":
    main()
