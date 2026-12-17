#!/usr/bin/env python3
"""Verify repository version declarations match a stable release tag.

Run against the commit the release tag points to. Any mismatch aborts release
and image publication so the tagged source, docs and build defaults stay
consistent with the image tag.
"""

import argparse
import re
import sys
from pathlib import Path

STABLE_VERSION_RE = re.compile(r"^v\d+\.\d+\.\d+$")

CHECKS = [
    ("README.md", "当前版本：`{version}`。"),
    ("README.md", "镜像在 `compose.yaml` 中固定为 `ghcr.io/fei-ai-hub/notify-hub:{version}`"),
    ("README.md", "| 应用镜像 | ghcr.io/fei-ai-hub/notify-hub:{version} |"),
    ("AGENTS.md", "- 版本：`{version}`。"),
    ("Dockerfile", "ARG VERSION={version}"),
    ("Makefile", "VERSION ?= {version}"),
    ("compose.yaml", "image: ghcr.io/fei-ai-hub/notify-hub:{version}"),
    ("compose.dev.yaml", "image: notify-hub:{version}"),
    ("compose.dev.yaml", 'VERSION: "{version}"'),
    ("compose.e2e.yaml", 'VERSION: "{version}"'),
    ("docs/operations.md", "image: ghcr.io/fei-ai-hub/notify-hub:{version}"),
]


def main():
    parser = argparse.ArgumentParser(description="Check release version declarations")
    parser.add_argument("--version", required=True, help="release tag, e.g. v0.9.1")
    parser.add_argument("--root", default=".", help="repository root")
    args = parser.parse_args()

    if not STABLE_VERSION_RE.match(args.version):
        print(
            f"version must be a stable semver tag vMAJOR.MINOR.PATCH: {args.version!r}",
            file=sys.stderr,
        )
        return 1

    root = Path(args.root)
    errors = []
    for relative_path, template in CHECKS:
        expected = template.format(version=args.version)
        path = root / relative_path
        if not path.is_file():
            errors.append(f"{relative_path}: file not found")
            continue
        content = path.read_text(encoding="utf-8")
        if expected not in content:
            errors.append(f"{relative_path}: missing expected text: {expected}")
    if errors:
        print(
            f"release version check failed for {args.version}:",
            file=sys.stderr,
        )
        for error in errors:
            print(f"  - {error}", file=sys.stderr)
        return 1
    print(f"release version check passed for {args.version} ({len(CHECKS)} declarations)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
