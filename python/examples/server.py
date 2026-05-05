from __future__ import annotations

import argparse
import asyncio

from mcp_grpc.auth import AuthContext, AuthPolicy
from mcp_grpc.server import MCPGrpcServer


async def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--addr", default="127.0.0.1:50052")
    parser.add_argument("--auth", choices=["none", "bearer", "apikey", "mtls"], default="none")
    parser.add_argument("--api-key", default="dev-key")
    args = parser.parse_args()

    policies = {
        "/mcp.v1.MCP/ListTools": AuthPolicy("/mcp.v1.MCP/ListTools", ["mcp:tools.list"]),
        "/mcp.v1.MCP/CallTool": AuthPolicy("/mcp.v1.MCP/CallTool", ["mcp:tools.call"]),
    }
    auth = AuthContext(
        allow_insecure=args.auth == "none" or args.auth == "mtls",
        api_keys={args.api_key: "apikey-user"} if args.auth == "apikey" else {},
        bearer_tokens={"dev-token": "bearer-user"} if args.auth == "bearer" else {},
        policies=policies,
    )
    server = MCPGrpcServer(auth_context=auth)
    await server.start(args.addr)
    print(f"python mcp grpc server listening on {args.addr} auth={args.auth}")
    await server.wait()


if __name__ == "__main__":
    asyncio.run(main())
