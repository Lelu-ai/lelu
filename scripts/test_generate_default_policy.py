"""Tests for scripts/generate-default-policy.py."""

import contextlib
import importlib.util
import io
import json
import shutil
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
spec = importlib.util.spec_from_file_location("generate_default_policy", ROOT / "scripts/generate-default-policy.py")
gen = importlib.util.module_from_spec(spec)
spec.loader.exec_module(gen)


class GenerateDefaultPolicyTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        for path in (gen.SOURCE, gen.SANDBOX, gen.HOSTED, gen.STARTER, gen.STARTER_YAML):
            (self.root / path).parent.mkdir(parents=True, exist_ok=True)
            shutil.copy(ROOT / path, self.root / path)

    def run_main(self, *argv):
        out = io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(out):
            code = gen.main(list(argv), root=self.root)
        return code, out.getvalue()

    def edit(self, path, old, new):
        text = (self.root / path).read_text(encoding="utf-8")
        self.assertIn(old, text)
        (self.root / path).write_text(text.replace(old, new, 1), encoding="utf-8")

    def test_the_repository_is_current(self):
        self.assertEqual(self.run_main("--check"), (0, ""))

    def test_a_hand_edited_block_fails_the_check_and_is_rewritten(self):
        for path, old, new in (
            (gen.SANDBOX, '{ match: "*wipe*" },', ""),
            (gen.HOSTED, 'match: "*_token"', 'match: "*token"'),
            (gen.STARTER, '{ id: "allow-view", match: "view_*", decision: "allow" },', ""),
        ):
            with self.subTest(path):
                before = (self.root / path).read_text(encoding="utf-8")
                self.edit(path, old, new)
                code, out = self.run_main("--check")
                self.assertEqual(code, 1)
                self.assertIn(f"{path} does not match", out)
                self.assertEqual(self.run_main()[0], 0)
                self.assertEqual((self.root / path).read_text(encoding="utf-8"), before)

    def test_a_new_rule_reaches_all_three(self):
        self.edit(gen.SOURCE, '{"id": "wipe", "match": "*wipe*"},', '{"id": "wipe", "match": "*wipe*"}, {"id": "shred", "match": "*shred*"},')
        self.assertEqual(self.run_main()[0], 0)
        for path in (gen.SANDBOX, gen.HOSTED, gen.STARTER):
            self.assertIn('"*shred*"', (self.root / path).read_text(encoding="utf-8"), path)

    def test_a_difference_needs_a_reason(self):
        source = json.loads((self.root / gen.SOURCE).read_text(encoding="utf-8"))
        source["groups"][0]["rules"][0]["in"] = ["starter"]
        (self.root / gen.SOURCE).write_text(json.dumps(source), encoding="utf-8")
        code, out = self.run_main("--check")
        self.assertEqual(code, 1)
        self.assertIn("rule delete (*delete*): applies only to starter, so it needs a `why`", out)

    def test_the_argument_conditions_must_stay_the_same(self):
        self.edit(gen.HOSTED, "k.matches(\"(?i)^(input|args?)$\")", "k.matches(\"(?i)^(input)$\")")
        code, out = self.run_main("--check")
        self.assertEqual(code, 1)
        self.assertIn("cloud-review-secret-path-input (config/auth.yaml) must be the same", out)

    def test_a_missing_marker_is_an_error(self):
        self.edit(gen.HOSTED, "# END GENERATED cloud-secrets", "#")
        code, out = self.run_main("--check")
        self.assertEqual(code, 1)
        self.assertIn("END GENERATED cloud-secrets", out)


if __name__ == "__main__":
    unittest.main()
