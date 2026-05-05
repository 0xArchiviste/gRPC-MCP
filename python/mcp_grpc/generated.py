"""Helpers to import generated protobuf modules."""

from __future__ import annotations

import sys
from pathlib import Path

_GEN_ROOT = Path(__file__).resolve().parent / "_gen"
if str(_GEN_ROOT) not in sys.path:
    sys.path.insert(0, str(_GEN_ROOT))

from mcp.v1 import mcp_pb2, mcp_pb2_grpc  # type: ignore  # noqa: E402

__all__ = ["mcp_pb2", "mcp_pb2_grpc"]
