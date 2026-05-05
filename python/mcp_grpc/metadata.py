from __future__ import annotations

from typing import Iterable, Sequence, Tuple

Metadata = Sequence[Tuple[str, str]]


def build_metadata(
    protocol_version: str | None = None,
    session_id: str | None = None,
    resume_cursor: str | None = None,
    authorization: str | None = None,
    api_key: str | None = None,
) -> list[tuple[str, str]]:
    out: list[tuple[str, str]] = []
    if protocol_version:
        out.append(("mcp-protocol-version", protocol_version))
    if session_id:
        out.append(("mcp-session-id", session_id))
    if resume_cursor:
        out.append(("mcp-resume-cursor", resume_cursor))
    if authorization:
        out.append(("authorization", authorization))
    if api_key:
        out.append(("x-mcp-api-key", api_key))
    return out


def merge_metadata(*items: Iterable[tuple[str, str]]) -> list[tuple[str, str]]:
    merged: list[tuple[str, str]] = []
    for seq in items:
        merged.extend(seq)
    return merged
