"""Local prompt-injection classifier for the Lelu engine's ``http`` backend.

Runs an open-weight text classifier (ONNX) on this machine, so the text the
engine screens never leaves it. The engine calls it when
``LELU_INJECTION_DETECTORS`` names ``http`` (see docs/INJECTION_CLASSIFIER.md):

    POST /classify   {"text": "...", "normalized": "...", "fields": [...]}
    ->               {"score": 0.0-1.0, "label": "...", "reason": "..."}

    GET  /healthz    {"status": "ok", "model": "..."}

The score is the model's probability that the text is an injection. Text
longer than the model's window is split into overlapping windows and the
highest score wins. At most CLASSIFIER_MAX_WINDOWS windows are scored; past
that, the first ones and the last one (the engine's heuristic layers still
read all of it). ``text`` is the request's fields joined, so a payload split
across fields reads as one; ``normalized`` (the engine's folded form, with
smuggled Unicode written out) is scored too when the text hides characters.

Settings (environment):

    CLASSIFIER_MODEL_DIR   folder with model.onnx, tokenizer.json, config.json
                           (default /models/current)
    CLASSIFIER_HOST        default 0.0.0.0
    CLASSIFIER_PORT        default 8090
    CLASSIFIER_TOKEN       if set, requests need "Authorization: Bearer <it>"
                           (the engine sends LELU_INJECTION_HTTP_TOKEN)
    CLASSIFIER_LABELS      comma-separated labels that mean "injection";
                           default: read from config.json (INJECTION,
                           MALICIOUS, JAILBREAK, or LABEL_1 for Prompt Guard)
    CLASSIFIER_MAX_WINDOWS 512-token windows scored per request, default 4.
                           Each costs about 0.2-2 s of CPU with the default
                           model, so this bounds the latency of long text
    CLASSIFIER_THREADS     ONNX Runtime intra-op threads, default 0 (auto)

Only the Python standard library, numpy, onnxruntime and tokenizers are used.
"""

from __future__ import annotations

import hmac
import json
import logging
import os
import sys
import unicodedata
from http import HTTPStatus
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

import numpy as np
import onnxruntime as ort
from tokenizers import Tokenizer

log = logging.getLogger("lelu-classifier")

# The engine sends at most 64 KiB of text plus its normalized form and the
# fields; anything far past that is not from the engine.
MAX_BODY_BYTES = 512 << 10
MAX_WINDOW_TOKENS = 512
WINDOW_STRIDE = 128  # tokens shared by neighbouring windows
INJECTION_LABEL_NAMES = {"INJECTION", "MALICIOUS", "JAILBREAK", "UNSAFE"}


def _env_int(name: str, default: int, lo: int, hi: int) -> int:
    raw = os.environ.get(name, "").strip()
    if not raw:
        return default
    try:
        v = int(raw)
    except ValueError:
        raise SystemExit(f"{name}: want an integer, got {raw!r}")
    if not lo <= v <= hi:
        raise SystemExit(f"{name}: want {lo} to {hi}, got {v}")
    return v


def injection_label_ids(config: dict, override: str) -> list[int]:
    """Indices of the output labels that mean "injection"."""
    id2label = {int(k): str(v) for k, v in (config.get("id2label") or {}).items()}
    if not id2label:
        raise SystemExit("config.json has no id2label")
    if override.strip():
        want = {s.strip().upper() for s in override.split(",") if s.strip()}
        ids = [i for i, name in id2label.items() if name.upper() in want]
        if not ids:
            raise SystemExit(f"CLASSIFIER_LABELS {override!r} matches none of {sorted(id2label.values())}")
        return sorted(ids)
    ids = [i for i, name in id2label.items() if name.upper() in INJECTION_LABEL_NAMES]
    if ids:
        return sorted(ids)
    # Prompt Guard 2 is a two-way model labelled LABEL_0 (benign) and
    # LABEL_1 (malicious).
    if set(id2label.values()) == {"LABEL_0", "LABEL_1"}:
        return [1]
    raise SystemExit(
        f"can't tell which label means injection among {sorted(id2label.values())}: set CLASSIFIER_LABELS"
    )


class Classifier:
    def __init__(self, model_dir: Path, labels_override: str = "", max_windows: int = 4, threads: int = 0):
        config = json.loads((model_dir / "config.json").read_text())
        self.name = (model_dir / "MODEL").read_text().strip() if (model_dir / "MODEL").exists() else model_dir.name
        self.id2label = {int(k): str(v) for k, v in config["id2label"].items()}
        self.injection_ids = injection_label_ids(config, labels_override)
        self.max_windows = max_windows

        self.tokenizer = Tokenizer.from_file(str(model_dir / "tokenizer.json"))
        # Some tokenizer.json files pad every input to the full window (Prompt
        # Guard 2's do), which makes a ten-word input cost as much as 512
        # tokens. Batches are padded in score() instead.
        self.tokenizer.no_padding()
        self.tokenizer.enable_truncation(max_length=MAX_WINDOW_TOKENS, stride=WINDOW_STRIDE)
        self.pad_id = int(config.get("pad_token_id") or 0)

        opts = ort.SessionOptions()
        if threads:
            opts.intra_op_num_threads = threads
        self.session = ort.InferenceSession(
            str(model_dir / "model.onnx"), sess_options=opts, providers=["CPUExecutionProvider"]
        )
        self.input_names = {i.name for i in self.session.get_inputs()}

    def windows(self, text: str, limit: int) -> list:
        """Up to limit token windows of the text. Past the limit, the first
        limit-1 windows and the last one: an instruction meant to override
        what came before is usually at the end."""
        enc = self.tokenizer.encode(text)
        return pick_windows([enc, *enc.overflowing], limit)

    def score(self, texts: list[str]) -> tuple[float, str]:
        """Highest injection probability over the windows of every text,
        CLASSIFIER_MAX_WINDOWS in all, shared between the texts."""
        texts = [t for t in texts if t and t.strip()]
        wins = []
        for i, t in enumerate(texts):
            left = self.max_windows - len(wins)
            if left <= 0:
                break
            # Leave at least one window for each text still to come.
            share = max(1, left - (len(texts) - i - 1))
            wins.extend(self.windows(t, share))
        if not wins:
            return 0.0, ""
        width = max(len(w.ids) for w in wins)
        ids = np.full((len(wins), width), self.pad_id, dtype=np.int64)
        mask = np.zeros((len(wins), width), dtype=np.int64)
        for i, w in enumerate(wins):
            ids[i, : len(w.ids)] = w.ids
            mask[i, : len(w.attention_mask)] = w.attention_mask
        feed = {"input_ids": ids, "attention_mask": mask}
        if "token_type_ids" in self.input_names:
            feed["token_type_ids"] = np.zeros_like(ids)
        feed = {k: v for k, v in feed.items() if k in self.input_names}
        (logits,) = self.session.run(None, feed)[:1]
        logits = logits - logits.max(axis=1, keepdims=True)
        probs = np.exp(logits) / np.exp(logits).sum(axis=1, keepdims=True)
        per_window = probs[:, self.injection_ids].sum(axis=1)
        best = int(per_window.argmax())
        top_label = self.id2label[int(probs[best].argmax())]
        return float(per_window[best]), top_label


def pick_windows(windows: list, limit: int) -> list:
    """The first limit-1 windows and the last one, when there are more than
    limit."""
    if len(windows) <= limit:
        return windows
    if limit <= 1:
        return windows[:1]
    return windows[: limit - 1] + windows[-1:]


def has_hidden_text(s: str) -> bool:
    """True when s holds characters a reader doesn't see: Unicode tags,
    variation selectors, zero-width and bidi controls (format characters)."""
    for ch in s:
        cp = ord(ch)
        if 0xE0000 <= cp <= 0xE007F or 0xFE00 <= cp <= 0xFE0F or 0xE0100 <= cp <= 0xE01EF:
            return True
        if unicodedata.category(ch) == "Cf":
            return True
    return False


VALUE_SOURCES = {"args", "resource"}


def texts_from_request(body: dict) -> list[str]:
    """The texts to score.

    From the engine: the values of the call's arguments and resource, joined
    by newlines, so a payload split across fields reads as one. The action
    name, scope and argument keys are left out: classifiers trained on
    ordinary text misread them (on the benchmark, "process_input\\ntext\\n"
    in front of a benign sentence moved its score from 0.00 to 0.98). The
    engine's normalized form is added only when that text hides characters,
    for the same reason: it is folded (lowercased, confusables mapped to
    ASCII).

    From another client: ``text``, or the fields' texts."""
    fields = [f for f in body.get("fields") or [] if isinstance(f, dict) and isinstance(f.get("text"), str)]
    values = [f["text"] for f in fields if f.get("source") in VALUE_SOURCES and not f.get("key")]
    text = body.get("text")
    if values:
        main = "\n".join(values)
    elif isinstance(text, str) and text:
        main = text
    elif fields:
        main = "\n".join(f["text"] for f in fields)
    else:
        return []
    texts = [main]
    norm = body.get("normalized")
    if isinstance(norm, str) and norm and has_hidden_text(main):
        texts.append(norm)
    return texts


def make_handler(clf: Classifier, token: str):
    class Handler(BaseHTTPRequestHandler):
        server_version = "lelu-classifier"
        sys_version = ""

        def log_message(self, fmt, *args):  # quiet: one line per error only
            pass

        def _send(self, status: int, obj: dict):
            data = json.dumps(obj).encode()
            self.send_response(status)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)

        def do_GET(self):
            if self.path in ("/healthz", "/health"):
                self._send(HTTPStatus.OK, {"status": "ok", "model": clf.name})
            else:
                self._send(HTTPStatus.NOT_FOUND, {"error": "not found"})

        def do_POST(self):
            if self.path not in ("/classify", "/"):
                self._send(HTTPStatus.NOT_FOUND, {"error": "not found"})
                return
            if token:
                got = self.headers.get("Authorization", "")
                if not hmac.compare_digest(got.encode(), f"Bearer {token}".encode()):
                    self._send(HTTPStatus.UNAUTHORIZED, {"error": "unauthorized"})
                    return
            try:
                n = int(self.headers.get("Content-Length", "0"))
            except ValueError:
                n = -1
            if n < 0 or n > MAX_BODY_BYTES:
                self._send(HTTPStatus.REQUEST_ENTITY_TOO_LARGE, {"error": "body too large"})
                return
            try:
                body = json.loads(self.rfile.read(n) or b"{}")
                if not isinstance(body, dict):
                    raise ValueError("want a JSON object")
            except ValueError as e:
                self._send(HTTPStatus.BAD_REQUEST, {"error": f"bad request: {e}"})
                return
            try:
                score, label = clf.score(texts_from_request(body))
            except Exception:  # an inference failure: the engine logs it and drops this backend's score
                log.exception("classify failed")
                self._send(HTTPStatus.INTERNAL_SERVER_ERROR, {"error": "classifier failed"})
                return
            self._send(
                HTTPStatus.OK,
                {"score": round(score, 6), "label": label, "reason": f"{clf.name}: {label} ({score:.2f})"},
            )

    return Handler


def main() -> None:
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(name)s %(message)s", stream=sys.stderr)
    model_dir = Path(os.environ.get("CLASSIFIER_MODEL_DIR", "/models/current"))
    clf = Classifier(
        model_dir,
        labels_override=os.environ.get("CLASSIFIER_LABELS", ""),
        max_windows=_env_int("CLASSIFIER_MAX_WINDOWS", 4, 1, 64),
        threads=_env_int("CLASSIFIER_THREADS", 0, 0, 256),
    )
    host = os.environ.get("CLASSIFIER_HOST", "0.0.0.0")
    port = _env_int("CLASSIFIER_PORT", 8090, 1, 65535)
    token = os.environ.get("CLASSIFIER_TOKEN", "").strip()
    # Warm up, so the first real request doesn't pay for it.
    clf.score(["warm up"])
    srv = ThreadingHTTPServer((host, port), make_handler(clf, token))
    srv.daemon_threads = True
    log.info(
        "serving %s on %s:%d (injection labels: %s, token %s)",
        clf.name, host, port, [clf.id2label[i] for i in clf.injection_ids], "required" if token else "not set",
    )
    try:
        srv.serve_forever()
    except KeyboardInterrupt:
        pass


if __name__ == "__main__":
    main()
