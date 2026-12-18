#!/usr/bin/env python3
"""Unit tests for scripts/validate-release-please.py."""

from __future__ import annotations

import importlib.util
import json
import tempfile
import unittest
from pathlib import Path

SCRIPT_PATH = Path(__file__).resolve().parent / "validate-release-please.py"
SPEC = importlib.util.spec_from_file_location("validate_release_please", SCRIPT_PATH)
assert SPEC is not None and SPEC.loader is not None
validator = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(validator)

CLEAN_CHANGELOG = """# Changelog

## [0.2.0](https://example.com/compare/v0.1.0...v0.2.0) (2026-04-01)

### Features

* add policy replay ([1234567](https://example.com/commit/1234567))

## [0.1.0](https://example.com/releases/tag/v0.1.0) (2026-03-01)

### Bug Fixes

* fix initial startup ([abcdef0](https://example.com/commit/abcdef0))
"""


def write_repo(
    root: Path,
    config: dict | str,
    manifest: dict | str,
    changelogs: dict[str, str] | None = None,
    extra_files: list[str] | None = None,
    create_dirs: list[str] | None = None,
) -> None:
    gh = root / ".github"
    gh.mkdir(parents=True, exist_ok=True)
    if isinstance(config, str):
        (gh / "release-please-config.json").write_text(config, encoding="utf-8")
    else:
        (gh / "release-please-config.json").write_text(
            json.dumps(config, indent=2), encoding="utf-8"
        )
    if isinstance(manifest, str):
        (gh / "release-please-manifest.json").write_text(manifest, encoding="utf-8")
    else:
        (gh / "release-please-manifest.json").write_text(
            json.dumps(manifest, indent=2), encoding="utf-8"
        )

    for rel_dir in create_dirs or []:
        (root / rel_dir).mkdir(parents=True, exist_ok=True)

    for rel_path, content in (changelogs or {}).items():
        target = root / rel_path
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_text(content, encoding="utf-8")

    for rel_path in extra_files or []:
        target = root / rel_path
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_text('{"version": "0.1.0"}\n', encoding="utf-8")


class ValidateReleasePleaseTests(unittest.TestCase):
    def test_actual_repo_is_valid(self) -> None:
        errors = validator.validate_repo(validator.ROOT)
        self.assertEqual(errors, [])

    def test_combined_mode_without_root_package_accepts_default_group_title(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            config = {
                "pull-request-title-pattern": "release${scope}:${component} ${version}",
                "packages": {
                    "engine": {
                        "component": "engine",
                        "release-type": "go",
                    },
                    "sdk/python": {
                        "component": "python-sdk",
                        "release-type": "python",
                    },
                },
            }
            manifest = {
                "engine": "0.4.4",
                "sdk/python": "0.5.4",
            }
            write_repo(
                root,
                config,
                manifest,
                changelogs={
                    "engine/CHANGELOG.md": CLEAN_CHANGELOG,
                    "sdk/python/CHANGELOG.md": CLEAN_CHANGELOG,
                },
            )
            errors = validator.validate_repo(root)
            self.assertEqual(errors, [])

    def test_root_dot_package_configuration_valid(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            config = {
                "pull-request-title-pattern": "release${scope}:${component} ${version}",
                "group-pull-request-title-pattern": "release${scope}:${component} ${version}",
                "packages": {
                    ".": {
                        "release-type": "simple",
                    },
                    "sdk/go": {
                        "component": "go-sdk",
                        "release-type": "go",
                    },
                },
            }
            manifest = {
                ".": "1.2.3",
                "sdk/go": "0.2.1",
            }
            write_repo(
                root,
                config,
                manifest,
                changelogs={
                    "CHANGELOG.md": CLEAN_CHANGELOG,
                    "sdk/go/CHANGELOG.md": CLEAN_CHANGELOG,
                },
            )
            errors = validator.validate_repo(root)
            self.assertEqual(errors, [])

    def test_missing_root_package_with_invalid_group_pattern_rejected(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            config = {
                "pull-request-title-pattern": "release${scope}:${component} ${version}",
                "group-pull-request-title-pattern": "release${scope}:${component} ${version}",
                "packages": {
                    "engine": {"component": "engine", "release-type": "go"},
                    "sdk/go": {"component": "go-sdk", "release-type": "go"},
                },
            }
            manifest = {"engine": "0.4.4", "sdk/go": "0.2.1"}
            write_repo(
                root,
                config,
                manifest,
                changelogs={
                    "engine/CHANGELOG.md": CLEAN_CHANGELOG,
                    "sdk/go/CHANGELOG.md": CLEAN_CHANGELOG,
                },
            )
            errors = validator.validate_repo(root)
            self.assertTrue(
                any("without a '.' root package" in err for err in errors),
                f"Expected missing root package group-title error, got: {errors}",
            )

    def test_group_pattern_without_named_placeholders_rejected(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            config = {
                "pull-request-title-pattern": "release${scope}:${component} ${version}",
                "group-pull-request-title-pattern": "chore: release",
                "packages": {
                    "engine": {"component": "engine", "release-type": "go"},
                    "sdk/go": {"component": "go-sdk", "release-type": "go"},
                },
            }
            manifest = {"engine": "0.4.4", "sdk/go": "0.2.1"}
            write_repo(
                root,
                config,
                manifest,
                changelogs={
                    "engine/CHANGELOG.md": CLEAN_CHANGELOG,
                    "sdk/go/CHANGELOG.md": CLEAN_CHANGELOG,
                },
            )
            errors = validator.validate_repo(root)
            self.assertTrue(
                any("does not match its own parse regex" in err for err in errors),
                f"Expected invalid group pattern error, got: {errors}",
            )

    def test_pull_request_title_pattern_missing_placeholders_rejected(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            config = {
                "pull-request-title-pattern": "release: ${version}",
                "packages": {
                    "engine": {"component": "engine", "release-type": "go"},
                },
            }
            manifest = {"engine": "0.4.4"}
            write_repo(
                root,
                config,
                manifest,
                changelogs={"engine/CHANGELOG.md": CLEAN_CHANGELOG},
            )
            errors = validator.validate_repo(root)
            self.assertTrue(any("${scope}" in err for err in errors), errors)
            self.assertTrue(any("${component}" in err for err in errors), errors)

    def test_pull_request_title_pattern_double_space_rejected(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            config = {
                "pull-request-title-pattern": "release${scope}: ${component} ${version}",
                "packages": {
                    "engine": {"component": "engine", "release-type": "go"},
                },
            }
            manifest = {"engine": "0.4.4"}
            write_repo(
                root,
                config,
                manifest,
                changelogs={"engine/CHANGELOG.md": CLEAN_CHANGELOG},
            )
            errors = validator.validate_repo(root)
            self.assertTrue(
                any("double space" in err for err in errors),
                f"Expected double-space error, got: {errors}",
            )

    def test_pull_request_title_pattern_with_component_no_space_allowed(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            config = {
                "component-no-space": True,
                "pull-request-title-pattern": "release${scope}: ${component} ${version}",
                "packages": {
                    "engine": {"component": "engine", "release-type": "go"},
                },
            }
            manifest = {"engine": "0.4.4"}
            write_repo(
                root,
                config,
                manifest,
                changelogs={"engine/CHANGELOG.md": CLEAN_CHANGELOG},
            )
            errors = validator.validate_repo(root)
            self.assertEqual(errors, [])

    def test_duplicate_changelog_entries_detected(self) -> None:
        dup_changelog = """# Changelog

## [0.2.0](https://example.com/compare/v0.1.0...v0.2.0) (2026-04-01)

### Bug Fixes

* **engine:** avoid duplicate entry ([1111111](https://example.com/commit/1111111))
* **engine:** avoid duplicate entry ([2222222](https://example.com/commit/2222222)), closes [#126](https://example.com/issues/126)
"""
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            config = {
                "pull-request-title-pattern": "release${scope}:${component} ${version}",
                "packages": {
                    "engine": {"component": "engine", "release-type": "go"},
                },
            }
            manifest = {"engine": "0.2.0"}
            write_repo(
                root,
                config,
                manifest,
                changelogs={"engine/CHANGELOG.md": dup_changelog},
            )
            errors = validator.validate_repo(root)
            self.assertTrue(
                any("Duplicate changelog entry" in err for err in errors),
                f"Expected duplicate changelog error, got: {errors}",
            )

    def test_same_changelog_text_in_different_versions_allowed(self) -> None:
        multi_ver_changelog = """# Changelog

## [0.2.0](https://example.com/compare/v0.1.0...v0.2.0) (2026-04-01)

### Miscellaneous

* update dependencies ([2222222](https://example.com/commit/2222222))

## [0.1.0](https://example.com/releases/tag/v0.1.0) (2026-03-01)

### Miscellaneous

* update dependencies ([1111111](https://example.com/commit/1111111))
"""
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            config = {
                "pull-request-title-pattern": "release${scope}:${component} ${version}",
                "packages": {
                    "engine": {"component": "engine", "release-type": "go"},
                },
            }
            manifest = {"engine": "0.2.0"}
            write_repo(
                root,
                config,
                manifest,
                changelogs={"engine/CHANGELOG.md": multi_ver_changelog},
            )
            errors = validator.validate_repo(root)
            self.assertEqual(errors, [])

    def test_malformed_manifest_json_rejected(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            config = {
                "packages": {
                    "engine": {"component": "engine", "release-type": "go"},
                },
            }
            write_repo(
                root,
                config,
                "{not valid json",
                changelogs={"engine/CHANGELOG.md": CLEAN_CHANGELOG},
            )
            errors = validator.validate_repo(root)
            self.assertTrue(
                any("failed to parse" in err and "manifest" in err for err in errors),
                f"Expected malformed manifest error, got: {errors}",
            )

    def test_invalid_semver_in_manifest_rejected(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            config = {
                "pull-request-title-pattern": "release${scope}:${component} ${version}",
                "packages": {
                    "engine": {"component": "engine", "release-type": "go"},
                },
            }
            manifest = {"engine": "v0.4"}
            write_repo(
                root,
                config,
                manifest,
                changelogs={"engine/CHANGELOG.md": CLEAN_CHANGELOG},
            )
            errors = validator.validate_repo(root)
            self.assertTrue(
                any("Invalid semver version" in err for err in errors),
                f"Expected invalid semver error, got: {errors}",
            )

    def test_missing_package_path_and_extra_files_rejected(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            config = {
                "pull-request-title-pattern": "release${scope}:${component} ${version}",
                "packages": {
                    "sdk/missing": {
                        "component": "missing-sdk",
                        "release-type": "node",
                        "extra-files": [
                            {"type": "json", "path": "server.json", "jsonpath": "$.version"}
                        ],
                    },
                },
            }
            manifest = {"sdk/missing": "0.1.0"}
            write_repo(root, config, manifest)
            errors = validator.validate_repo(root)
            self.assertTrue(
                any("Package directory does not exist: sdk/missing" in err for err in errors),
                errors,
            )
            self.assertTrue(
                any("Missing changelog file: sdk/missing/CHANGELOG.md" in err for err in errors),
                errors,
            )
            self.assertTrue(
                any("Missing extra-file for 'sdk/missing': sdk/missing/server.json" in err for err in errors),
                errors,
            )


if __name__ == "__main__":
    unittest.main()
