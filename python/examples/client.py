from __future__ import annotations

import argparse
import asyncio

from google.protobuf import struct_pb2

from mcp_grpc.client import MCPGrpcClient
from mcp_grpc.generated import mcp_pb2


def _init_request() -> mcp_pb2.InitializeRequest:
    values = struct_pb2.Struct()
    values.update({"sampling": {}, "roots": {"listChanged": True}})
    return mcp_pb2.InitializeRequest(
        protocol_version="2025-06-18",
        capabilities=mcp_pb2.CapabilitySet(values=values),
        client_info=mcp_pb2.ClientInfo(name="py-example-client", title="Python Example Client", version="0.1.0"),
    )


async def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--addr", default="127.0.0.1:50052")
    parser.add_argument("--auth", choices=["none", "bearer", "apikey", "mtls"], default="none")
    parser.add_argument("--api-key", default="dev-key")
    parser.add_argument("--bearer-token", default="dev-token")
    parser.add_argument("--echo", default="hello from python client")
    args = parser.parse_args()

    if args.auth == "bearer":
        client = MCPGrpcClient.from_bearer(args.addr, token_source=lambda: args.bearer_token)
    elif args.auth == "apikey":
        client = MCPGrpcClient.from_api_key(args.addr, api_key=args.api_key)
    elif args.auth == "mtls":
        client = MCPGrpcClient.from_mtls(args.addr)
    else:
        client = MCPGrpcClient.insecure(args.addr)

    await client.initialize(_init_request())
    tools = await client.list_tools()
    print("tools:", [t.name for t in tools.tools])
    result = await client.call_tool("echo", {"echo": args.echo}, progress_callback=lambda p: print("progress:", p.percentage, p.message))
    print("result:", result)
    await client.shutdown()
    await client.close()


if __name__ == "__main__":
    asyncio.run(main())
