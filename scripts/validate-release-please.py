#!/usr/bin/env python3
"""Validate release-please configuration, manifest, title patterns, and changelogs.

Checks:
1. Valid JSON for .github/release-please-config.json and .github/release-please-manifest.json.
2. Allowed schema keys at root and per-package levels.
3. Exact package parity between config and manifest, valid semver versions, and existing paths
   (package directories, changelog files, and extra-files targets).
4. PR title pattern checks matching release-please's PullRequestTitle.generateMatchPattern:
   - Includes ${scope}, ${component}, and ${version} (prevents runtime warnings).
   - No double-space formatting bug before ${component} when component-no-space is false.
   - Round-trips cleanly for every configured package component and version.
   - Multi-package configs without a root "." package must not rely on a grouped PR title
     pattern that either omits required placeholders or breaks merge-time parsing.
5. No duplicate bullet entries within the same version section of any managed CHANGELOG.md.
"""

from __future__ import annotations

import json
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
CONFIG_PATH = ROOT / ".github" / "release-please-config.json"
MANIFEST_PATH = ROOT / ".github" / "release-please-manifest.json"

SEMVER_RE = re.compile(r"^\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$")
VERSION_HEADING_RE = re.compile(r"^## \[?([^\]]+)\]?")
COMMIT_LINK_SUFFIX_RE = re.compile(
    r"\s*\(\[[0-9a-f]{7,}\]\([^)]+\)\)(?:,\s*closes\s+.*)?$"
)

# Valid keys from googleapis/release-please schemas/config.json (v16).
VALID_PACKAGE_KEYS = {
    "release-type",
    "bump-minor-pre-major",
    "bump-patch-for-minor-pre-major",
    "prerelease-type",
    "versioning",
    "changelog-sections",
    "release-as",
    "skip-github-release",
    "draft",
    "prerelease",
    "draft-pull-request",
    "extra-label",
    "include-component-in-tag",
    "include-v-in-tag",
    "changelog-type",
    "changelog-host",
    "changelog-path",
    "pull-request-title-pattern",
    "pull-request-header",
    "pull-request-footer",
    "separate-pull-requests",
    "always-update",
    "tag-separator",
    "date-format",
    "extra-files",
    "version-file",
    "snapshot-label",
    "initial-version",
    "exclude-paths",
    "component",
    "package-name",
    "component-no-space",
    "skip-changelog",
    "skip-snapshot",
    "monorepo-tags",
}

VALID_ROOT_KEYS = VALID_PACKAGE_KEYS | {
    "$schema",
    "packages",
    "bootstrap-sha",
    "last-release-sha",
    "always-link-local",
    "plugins",
    "signoff",
    "group-pull-request-title-pattern",
    "release-search-depth",
    "commit-search-depth",
    "sequential-calls",
    "label",
    "release-label",
}

DEFAULT_PR_TITLE_PATTERN = "chore${scope}: release${component} ${version}"
MANIFEST_PR_TITLE_PATTERN = "chore: release ${branch}"


def compile_title_regex(pattern: str, component_no_space: bool) -> re.Pattern[str]:
    """Mirror release-please build/src/util/pull-request-title.js generateMatchPattern."""
    escaped = (
        pattern.replace("[", r"\[")
        .replace("]", r"\]")
        .replace("(", r"\(")
        .replace(")", r"\)")
        .replace("${scope}", r"(\((?P<branch>[\w\-./]+)\))?")
        .replace(
            "${component}",
            r"?(?P<component>@?[\w\-./]*)?"
            if component_no_space
            else r" ?(?P<component>@?[\w\-./]*)?",
        )
        .replace("${version}", r"v?(?P<version>[0-9].*)")
        .replace("${branch}", r"(?P<branch>[\w\-./]+)?")
    )
    return re.compile(f"^{escaped}$")


def render_title(
    pattern: str,
    branch: str | None,
    component: str | None,
    version: str | None,
    component_no_space: bool,
) -> str:
    """Mirror release-please PullRequestTitle.toString()."""
    scope = f"({branch})" if branch else ""
    if component_no_space:
        comp = component or ""
        if not comp:
            pattern = pattern.replace("${component} ", "")
    else:
        comp = f" {component}" if component else ""
    ver = version or ""
    return (
        pattern.replace("${scope}", scope)
        .replace("${component}", comp)
        .replace("${version}", ver)
        .replace("${branch}", branch or "")
        .strip()
    )


def validate_title_pattern(
    pattern: str,
    label: str,
    component_no_space: bool,
    errors: list[str],
) -> None:
    for token in ("${scope}", "${component}", "${version}"):
        if token not in pattern:
            errors.append(
                f"{label} ({pattern!r}) is missing {token!r} "
                f"(causes release-please warning: pullRequestTitlePattern miss the part of '{token}')"
            )
    if not component_no_space and " ${component}" in pattern:
        errors.append(
            f"{label} ({pattern!r}) has a space before ${{component}} while component-no-space is false; "
            "release-please prepends a space automatically, producing a double space in PR titles"
        )


def validate_changelog(changelog_path: Path, rel_display: str, errors: list[str]) -> None:
    if not changelog_path.is_file():
        errors.append(f"Missing changelog file: {rel_display}")
        return

    lines = changelog_path.read_text(encoding="utf-8").splitlines()
    current_version: str | None = None
    seen: dict[str, int] = {}

    for lineno, line in enumerate(lines, start=1):
        heading = VERSION_HEADING_RE.match(line)
        if heading:
            current_version = heading.group(1)
            seen = {}
            continue
        if line.startswith("* "):
            normalized = COMMIT_LINK_SUFFIX_RE.sub("", line).strip()
            if normalized in seen:
                first_line = seen[normalized]
                errors.append(
                    f"Duplicate changelog entry in {rel_display} [{current_version}] "
                    f"at lines {first_line} and {lineno}: {normalized}"
                )
            else:
                seen[normalized] = lineno


def main() -> int:
    errors: list[str] = []

    try:
        config = json.loads(CONFIG_PATH.read_text(encoding="utf-8"))
    except Exception as exc:
        print(f"ERROR: failed to parse {CONFIG_PATH.relative_to(ROOT)}: {exc}", file=sys.stderr)
        return 1

    try:
        manifest = json.loads(MANIFEST_PATH.read_text(encoding="utf-8"))
    except Exception as exc:
        print(f"ERROR: failed to parse {MANIFEST_PATH.relative_to(ROOT)}: {exc}", file=sys.stderr)
        return 1

    if not isinstance(config, dict):
        errors.append(".github/release-please-config.json must be a JSON object")
    if not isinstance(manifest, dict):
        errors.append(".github/release-please-manifest.json must be a JSON object")
    if errors:
        for err in errors:
            print(f"ERROR: {err}", file=sys.stderr)
        return 1

    unknown_root = sorted(set(config.keys()) - VALID_ROOT_KEYS)
    if unknown_root:
        errors.append(f"Unknown root key(s) in release-please-config.json: {unknown_root}")

    packages = config.get("packages")
    if not isinstance(packages, dict) or not packages:
        errors.append("release-please-config.json must define a non-empty 'packages' object")
        for err in errors:
            print(f"ERROR: {err}", file=sys.stderr)
        return 1

    config_pkgs = set(packages.keys())
    manifest_pkgs = set(manifest.keys())
    if config_pkgs != manifest_pkgs:
        only_cfg = sorted(config_pkgs - manifest_pkgs)
        only_man = sorted(manifest_pkgs - config_pkgs)
        if only_cfg:
            errors.append(f"Packages in config but missing from manifest: {only_cfg}")
        if only_man:
            errors.append(f"Packages in manifest but missing from config: {only_man}")

    root_pattern = config.get("pull-request-title-pattern", DEFAULT_PR_TITLE_PATTERN)
    root_no_space = bool(config.get("component-no-space", False))
    validate_title_pattern(root_pattern, "pull-request-title-pattern", root_no_space, errors)

    separate_prs = config.get("separate-pull-requests")
    if separate_prs is None:
        separate_prs = len(packages) == 1

    if not separate_prs and len(packages) > 1:
        group_pattern = config.get("group-pull-request-title-pattern", MANIFEST_PR_TITLE_PATTERN)
        validate_title_pattern(
            group_pattern, "group-pull-request-title-pattern", root_no_space, errors
        )
        if "." not in packages:
            rendered = render_title(group_pattern, "main", None, None, root_no_space)
            regex = compile_title_regex(group_pattern, root_no_space)
            if not regex.match(rendered):
                errors.append(
                    f"Grouped PR title {rendered!r} (from {group_pattern!r} without a '.' root "
                    "package) does not match its own parse regex; release-please will fail with "
                    "'Bad pull request title' on merge. Set 'separate-pull-requests': true."
                )

    for pkg_path, pkg_cfg in packages.items():
        if not isinstance(pkg_cfg, dict):
            errors.append(f"Package config for {pkg_path!r} must be a JSON object")
            continue

        unknown_pkg = sorted(set(pkg_cfg.keys()) - VALID_PACKAGE_KEYS)
        if unknown_pkg:
            errors.append(f"Unknown key(s) in package {pkg_path!r}: {unknown_pkg}")

        pkg_dir = ROOT / pkg_path
        if not pkg_dir.is_dir():
            errors.append(f"Package directory does not exist: {pkg_path}")

        version = manifest.get(pkg_path)
        if not isinstance(version, str) or not SEMVER_RE.match(version):
            errors.append(f"Invalid semver version for {pkg_path!r} in manifest: {version!r}")
            version = "0.1.0"

        pkg_pattern = pkg_cfg.get("pull-request-title-pattern", root_pattern)
        pkg_no_space = bool(pkg_cfg.get("component-no-space", root_no_space))
        if "pull-request-title-pattern" in pkg_cfg:
            validate_title_pattern(
                pkg_pattern, f"packages[{pkg_path!r}].pull-request-title-pattern", pkg_no_space, errors
            )

        component = pkg_cfg.get("component") or pkg_cfg.get("package-name") or pkg_path
        rendered = render_title(pkg_pattern, "main", component, version, pkg_no_space)
        regex = compile_title_regex(pkg_pattern, pkg_no_space)
        match = regex.match(rendered)
        if not match:
            errors.append(
                f"Rendered PR title {rendered!r} for {pkg_path!r} does not match pattern {pkg_pattern!r}"
            )
        else:
            if match.group("branch") != "main":
                errors.append(
                    f"Parsed branch {match.group('branch')!r} != 'main' for title {rendered!r}"
                )
            if match.group("component") != component:
                errors.append(
                    f"Parsed component {match.group('component')!r} != {component!r} for title {rendered!r}"
                )
            if match.group("version") != version:
                errors.append(
                    f"Parsed version {match.group('version')!r} != {version!r} for title {rendered!r}"
                )

        changelog_rel = pkg_cfg.get("changelog-path", "CHANGELOG.md")
        changelog_file = pkg_dir / changelog_rel
        validate_changelog(changelog_file, f"{pkg_path}/{changelog_rel}", errors)

        for extra in pkg_cfg.get("extra-files", []):
            extra_rel = extra["path"] if isinstance(extra, dict) else extra
            extra_file = pkg_dir / extra_rel
            if not extra_file.is_file():
                errors.append(f"Missing extra-file for {pkg_path!r}: {pkg_path}/{extra_rel}")

    if errors:
        for err in errors:
            print(f"ERROR: {err}", file=sys.stderr)
        print(f"\nValidation failed with {len(errors)} error(s).", file=sys.stderr)
        return 1

    print(
        f"OK: release-please config, manifest ({len(packages)} packages), "
        "title patterns, and changelogs are valid."
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
