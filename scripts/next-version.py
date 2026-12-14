#!/usr/bin/env python3
"""Compute the next X.Y.Z version from existing git tags.

Starts at 0.0.0 when no matching tags exist. Patch and minor roll over at 100
(0.0.99 -> 0.1.0, 0.99.99 -> 1.0.0).
"""

from __future__ import annotations

import re
import sys
from typing import Iterable, Optional, Tuple

SEMVER_TAG_RE = re.compile(r"^v?(\d+)\.(\d+)\.(\d+)$")


def parse_version_tag(raw: str) -> Optional[Tuple[int, int, int]]:
    line = raw.strip()
    if not line:
        return None
    # Accept either bare tag names ("v0.0.1") or `git ls-remote` ref lines.
    if "\t" in line:
        line = line.split("\t")[-1]
    if line.startswith("refs/tags/"):
        line = line[len("refs/tags/") :]
    if line.endswith("^{}"):
        line = line[: -len("^{}")]
    match = SEMVER_TAG_RE.match(line.strip())
    if not match:
        return None
    return int(match.group(1)), int(match.group(2)), int(match.group(3))


def increment_version(ver: Tuple[int, int, int]) -> Tuple[int, int, int]:
    major, minor, patch = ver
    patch += 1
    if patch >= 100:
        patch = 0
        minor += 1
    if minor >= 100:
        minor = 0
        major += 1
    return major, minor, patch


def compute_next_version(tag_lines: Iterable[str]) -> str:
    versions = []
    for line in tag_lines:
        parsed = parse_version_tag(line)
        if parsed is not None:
            versions.append(parsed)
    if not versions:
        return "0.0.0"
    latest = max(versions)
    nxt = increment_version(latest)
    return f"{nxt[0]}.{nxt[1]}.{nxt[2]}"


def main() -> int:
    data = sys.stdin.read().splitlines()
    print(compute_next_version(data))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
