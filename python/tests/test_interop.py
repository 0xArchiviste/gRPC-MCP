from __future__ import annotations

import socket
import subprocess
import time
from pathlib import Path


ROOT = Path(__file__).resolve().parents[2]


def _wait_port(host: str, port: int, timeout: float = 10.0) -> None:
    deadline = time.time() + timeout
    while time.time() < deadline:
        with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
            sock.settimeout(0.2)
            if sock.connect_ex((host, port)) == 0:
                return
        time.sleep(0.2)
    raise TimeoutError(f"port {host}:{port} not ready")


def _run(cmd: list[str], timeout: float = 25.0) -> subprocess.CompletedProcess[str]:
    return subprocess.run(cmd, cwd=ROOT, text=True, capture_output=True, timeout=timeout, check=True)


def test_go_server_python_client_bearer() -> None:
    server = subprocess.Popen(
        ["go", "run", "./cmd/mcp-grpc-server", "--addr", "127.0.0.1:50061", "--auth", "bearer"],
        cwd=ROOT,
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        text=True,
    )
    try:
        _wait_port("127.0.0.1", 50061)
        result = _run(
            [
                "python3",
                "python/examples/client.py",
                "--addr",
                "127.0.0.1:50061",
                "--auth",
                "bearer",
                "--bearer-token",
                "dev-token",
            ]
        )
        assert "tools:" in result.stdout
        assert "result:" in result.stdout
    finally:
        server.terminate()
        server.wait(timeout=10)


def test_python_server_go_client_bearer() -> None:
    server = subprocess.Popen(
        ["python3", "python/examples/server.py", "--addr", "127.0.0.1:50062", "--auth", "bearer"],
        cwd=ROOT,
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        text=True,
    )
    try:
        _wait_port("127.0.0.1", 50062)
        result = _run(
            [
                "go",
                "run",
                "./cmd/mcp-grpc-client",
                "--addr",
                "127.0.0.1:50062",
                "--auth",
                "bearer",
                "--bearer-token",
                "dev-token",
            ]
        )
        assert "tool result:" in result.stderr + result.stdout
    finally:
        server.terminate()
        server.wait(timeout=10)


def test_cross_language_mtls_mode_demo() -> None:
    py_server = subprocess.Popen(
        ["python3", "python/examples/server.py", "--addr", "127.0.0.1:50063", "--auth", "mtls"],
        cwd=ROOT,
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        text=True,
    )
    go_server = subprocess.Popen(
        ["go", "run", "./cmd/mcp-grpc-server", "--addr", "127.0.0.1:50064", "--auth", "mtls"],
        cwd=ROOT,
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        text=True,
    )
    try:
        _wait_port("127.0.0.1", 50063)
        _wait_port("127.0.0.1", 50064)
        py_client = _run(["python3", "python/examples/client.py", "--addr", "127.0.0.1:50064", "--auth", "mtls"])
        go_client = _run(["go", "run", "./cmd/mcp-grpc-client", "--addr", "127.0.0.1:50063", "--auth", "mtls"])
        assert "result:" in py_client.stdout
        assert "tool result:" in go_client.stderr + go_client.stdout
    finally:
        py_server.terminate()
        go_server.terminate()
        py_server.wait(timeout=10)
        go_server.wait(timeout=10)
