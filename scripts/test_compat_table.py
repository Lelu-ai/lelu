"""Tests for scripts/compat-table.py."""

import contextlib
import importlib.util
import io
import json
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).resolve().parent / "compat-table.py"
spec = importlib.util.spec_from_file_location("compat_table", SCRIPT)
compat = importlib.util.module_from_spec(spec)
spec.loader.exec_module(compat)


class CompatTableTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        for path, _, _ in compat.COMPONENTS:
            (self.root / path).mkdir(parents=True)
        (self.root / ".github").mkdir()
        (self.root / "docs").mkdir()
        (self.root / "sdk/mcp/src").mkdir()
        (self.root / "sdk/mcp/src/local-engine.ts").write_text(
            "".join(f'export const {name} = "0.4.{i}";\n' for i, (name, _) in enumerate(compat.MIN_ENGINE))
        )
        self.release({path: "1.0.0" for path, _, _ in compat.COMPONENTS})
        self.doc = self.root / compat.DOC
        self.doc.write_text(f"before\n{compat.BEGIN}\nold\n{compat.END}\nafter\n")

    def release(self, versions):
        (self.root / ".github/release-please-manifest.json").write_text(json.dumps(versions))
        self.versions = versions

    def run_main(self, *argv):
        err = io.StringIO()
        with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(err):
            code = compat.main(list(argv), self.root)
        return code, err.getvalue()

    def test_check_fails_until_the_table_is_regenerated(self):
        self.assertEqual(self.run_main("--check")[0], 1)
        self.assertIn("old", self.doc.read_text())
        self.assertEqual(self.run_main()[0], 0)
        self.assertEqual(self.run_main("--check")[0], 0)
        self.release({**self.versions, "engine": "1.0.1"})
        code, err = self.run_main("--check")
        self.assertEqual(code, 1)
        self.assertIn("stale", err)

    def test_rewrites_only_the_block(self):
        self.run_main()
        text = self.doc.read_text()
        self.assertTrue(text.startswith("before\n") and text.endswith("\nafter\n"))
        self.assertIn("| Engine | 1.0.0 | tag `engine-v1.0.0` |", text)
        self.assertIn("engine 0.4.0 or later for", text)

    def test_package_manifest_must_agree(self):
        (self.root / "sdk/mcp/package.json").write_text('{"version": "1.0.2"}')
        code, err = self.run_main()
        self.assertEqual(code, 1)
        self.assertIn("sdk/mcp declares version 1.0.2", err)

    def test_new_package_must_be_listed(self):
        self.release({**self.versions, "sdk/ruby": "0.1.0"})
        code, err = self.run_main()
        self.assertEqual(code, 1)
        self.assertIn("sdk/ruby", err)


if __name__ == "__main__":
    unittest.main()
