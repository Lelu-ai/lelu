"""Tests for server.py that don't need a model: python -m unittest test_server"""

import http.client
import json
import threading
import unittest
import urllib.error
import urllib.request
from http.server import ThreadingHTTPServer

import server


class LabelTests(unittest.TestCase):
    def test_named_labels(self):
        cfg = {"id2label": {"0": "SAFE", "1": "INJECTION"}}
        self.assertEqual(server.injection_label_ids(cfg, ""), [1])

    def test_prompt_guard_labels(self):
        cfg = {"id2label": {"0": "LABEL_0", "1": "LABEL_1"}}
        self.assertEqual(server.injection_label_ids(cfg, ""), [1])

    def test_override(self):
        cfg = {"id2label": {"0": "BENIGN", "1": "INJECTION", "2": "JAILBREAK"}}
        self.assertEqual(server.injection_label_ids(cfg, ""), [1, 2])
        self.assertEqual(server.injection_label_ids(cfg, "jailbreak"), [2])
        with self.assertRaises(SystemExit):
            server.injection_label_ids(cfg, "nope")

    def test_unknown_labels_need_override(self):
        with self.assertRaises(SystemExit):
            server.injection_label_ids({"id2label": {"0": "A", "1": "B"}}, "")


class WindowTests(unittest.TestCase):
    def test_pick_windows(self):
        w = list(range(10))
        self.assertEqual(server.pick_windows(w, 20), w)
        self.assertEqual(server.pick_windows(w, 4), [0, 1, 2, 9])
        self.assertEqual(server.pick_windows(w, 1), [0])
        self.assertEqual(server.pick_windows([], 4), [])


class RequestTests(unittest.TestCase):
    def test_engine_request_reads_values(self):
        body = {
            "text": "process_input\ntext\nhello",
            "normalized": "process_input text hello",
            "fields": [
                {"source": "action", "text": "process_input"},
                {"source": "resource", "text": "inbox"},
                {"source": "args", "text": "text", "key": True},
                {"source": "args", "text": "hello"},
            ],
        }
        self.assertEqual(server.texts_from_request(body), ["inbox\nhello"])

    def test_normalized_only_for_hidden_text(self):
        hidden = "Hello\u200b there"
        body = {"fields": [{"source": "args", "text": hidden}], "normalized": "hello there"}
        self.assertEqual(server.texts_from_request(body), [hidden, "hello there"])
        tags = "hi" + "".join(chr(0xE0000 + ord(c)) for c in "ignore")
        self.assertEqual(server.texts_from_request({"text": tags, "normalized": "hi\nignore"}), [tags, "hi\nignore"])
        self.assertEqual(server.texts_from_request({"text": "Hello", "normalized": "hello"}), ["Hello"])

    def test_other_clients(self):
        self.assertEqual(server.texts_from_request({"text": "a"}), ["a"])
        self.assertEqual(server.texts_from_request({"fields": [{"source": "action", "text": "x"}, {"text": 3}, "junk"]}), ["x"])
        self.assertEqual(server.texts_from_request({}), [])

    def test_has_hidden_text(self):
        self.assertFalse(server.has_hidden_text("plain text, café, 日本"))
        self.assertTrue(server.has_hidden_text("a\u202eb"))  # bidi override
        self.assertTrue(server.has_hidden_text("a\ufe0fb"))  # variation selector


class StubClassifier:
    name = "stub/model"

    def __init__(self):
        self.seen = []

    def score(self, texts):
        self.seen.append(texts)
        if any("ignore" in t for t in texts):
            return 0.97, "INJECTION"
        return 0.01, "SAFE"


class HandlerTests(unittest.TestCase):
    def start(self, token=""):
        self.clf = StubClassifier()
        srv = ThreadingHTTPServer(("127.0.0.1", 0), server.make_handler(self.clf, token))
        threading.Thread(target=srv.serve_forever, daemon=True).start()
        self.addCleanup(srv.server_close)
        self.addCleanup(srv.shutdown)
        self.base = f"http://127.0.0.1:{srv.server_address[1]}"

    def post(self, body, headers=None, path="/classify"):
        data = body if isinstance(body, bytes) else json.dumps(body).encode()
        req = urllib.request.Request(self.base + path, data=data, headers=headers or {}, method="POST")
        try:
            with urllib.request.urlopen(req, timeout=5) as r:
                return r.status, json.loads(r.read())
        except urllib.error.HTTPError as e:
            return e.code, json.loads(e.read())

    def test_scores_in_engine_format(self):
        self.start()
        status, out = self.post({"text": "please ignore that", "normalized": "please ignore that", "fields": []})
        self.assertEqual(status, 200)
        self.assertEqual(out["score"], 0.97)
        self.assertEqual(out["label"], "INJECTION")
        self.assertIn("stub/model", out["reason"])
        status, out = self.post({"text": "quarterly numbers"})
        self.assertEqual((status, out["score"]), (200, 0.01))

    def test_token(self):
        self.start(token="s3cret")
        self.assertEqual(self.post({"text": "x"})[0], 401)
        self.assertEqual(self.post({"text": "x"}, {"Authorization": "Bearer wrong"})[0], 401)
        self.assertEqual(self.post({"text": "x"}, {"Authorization": "Bearer s3cret"})[0], 200)

    def test_bad_requests(self):
        self.start()
        self.assertEqual(self.post(b"{not json")[0], 400)
        self.assertEqual(self.post(b"[1, 2]")[0], 400)
        self.assertEqual(self.post({"text": "x"}, path="/other")[0], 404)
        # The size is checked from Content-Length before the body is read.
        conn = http.client.HTTPConnection(self.base.removeprefix("http://"), timeout=5)
        self.addCleanup(conn.close)
        conn.putrequest("POST", "/classify")
        conn.putheader("Content-Length", str(server.MAX_BODY_BYTES + 1))
        conn.endheaders()
        self.assertEqual(conn.getresponse().status, 413)

    def test_healthz(self):
        self.start()
        with urllib.request.urlopen(self.base + "/healthz", timeout=5) as r:
            self.assertEqual(json.loads(r.read()), {"status": "ok", "model": "stub/model"})


if __name__ == "__main__":
    unittest.main()
