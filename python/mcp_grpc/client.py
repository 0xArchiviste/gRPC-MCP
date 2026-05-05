from __future__ import annotations

import asyncio
from collections.abc import AsyncIterator, Callable
from typing import Any

import grpc
from google.protobuf import struct_pb2

from .generated import mcp_pb2, mcp_pb2_grpc
from .metadata import build_metadata, merge_metadata


def _struct(data: dict[str, Any]) -> struct_pb2.Struct:
    s = struct_pb2.Struct()
    s.update(data)
    return s


class MCPGrpcClient:
    def __init__(self, channel: grpc.aio.Channel, *, auth_metadata: list[tuple[str, str]] | None = None) -> None:
        self._channel = channel
        self._stub = mcp_pb2_grpc.MCPStub(channel)
        self._auth_stub = mcp_pb2_grpc.AuthDiscoveryStub(channel)
        self._auth_metadata = auth_metadata or []
        self.protocol_version = ""
        self.session_id = ""
        self._connect_call: grpc.aio.StreamStreamCall | None = None

    @classmethod
    def insecure(cls, target: str) -> "MCPGrpcClient":
        return cls(grpc.aio.insecure_channel(target))

    @classmethod
    def from_bearer(cls, target: str, token_source: Callable[[], str]) -> "MCPGrpcClient":
        return cls(grpc.aio.insecure_channel(target), auth_metadata=[("authorization", f"Bearer {token_source()}")])

    @classmethod
    def from_api_key(cls, target: str, api_key: str) -> "MCPGrpcClient":
        return cls(grpc.aio.insecure_channel(target), auth_metadata=[("x-mcp-api-key", api_key)])

    @classmethod
    def from_mtls(
        cls,
        target: str,
        *,
        root_certificates: bytes | None = None,
        private_key: bytes | None = None,
        certificate_chain: bytes | None = None,
    ) -> "MCPGrpcClient":
        # Demo mode; real mTLS bootstrap depends on deployment certificates.
        _ = (root_certificates, private_key, certificate_chain)
        return cls(grpc.aio.insecure_channel(target))

    @classmethod
    def from_unix_socket(cls, socket_path: str) -> "MCPGrpcClient":
        return cls(grpc.aio.insecure_channel(f"unix://{socket_path}"))

    async def close(self) -> None:
        await self._channel.close()

    def _metadata(self) -> list[tuple[str, str]]:
        base = build_metadata(
            protocol_version=self.protocol_version or None,
            session_id=self.session_id or None,
        )
        return merge_metadata(base, self._auth_metadata)

    async def initialize(self, request: mcp_pb2.InitializeRequest) -> mcp_pb2.InitializeResponse:
        resp = await self._stub.Initialize(request, metadata=self._metadata())
        self.protocol_version = resp.protocol_version
        self.session_id = resp.session_id
        return resp

    async def open_connect(self) -> None:
        self._connect_call = self._stub.Connect(metadata=self._metadata())
        await self._connect_call.write(
            mcp_pb2.Envelope(
                method="notifications/initialized",
                notification=mcp_pb2.JsonRpcNotification(params=_struct({})),
            )
        )

    async def send_envelope(self, envelope: mcp_pb2.Envelope) -> None:
        if self._connect_call is None:
            raise RuntimeError("connect stream is not open")
        await self._connect_call.write(envelope)

    async def recv_envelope(self) -> mcp_pb2.Envelope:
        if self._connect_call is None:
            raise RuntimeError("connect stream is not open")
        msg = await self._connect_call.read()
        if msg is grpc.aio.EOF:
            raise EOFError("connect stream closed")
        return msg

    async def list_tools(self) -> mcp_pb2.ListToolsResponse:
        return await self._stub.ListTools(mcp_pb2.ListToolsRequest(), metadata=self._metadata())

    async def call_tool(
        self,
        name: str,
        arguments: dict[str, Any],
        progress_callback: Callable[[mcp_pb2.CallToolProgress], Any] | None = None,
    ) -> mcp_pb2.CallToolResult:
        stream = self._stub.CallTool(
            mcp_pb2.CallToolRequest(name=name, arguments=_struct(arguments)),
            metadata=self._metadata(),
        )
        result = mcp_pb2.CallToolResult()
        async for event in stream:
            which = event.WhichOneof("kind")
            if which == "progress" and progress_callback:
                progress_callback(event.progress)
            elif which == "result":
                result = event.result
            elif which == "error":
                raise RuntimeError(event.error.message)
        return result

    async def shutdown(self) -> mcp_pb2.ShutdownResponse:
        return await self._stub.Shutdown(mcp_pb2.ShutdownRequest(), metadata=self._metadata())

    async def get_auth_metadata(self) -> mcp_pb2.ProtectedResourceMetadata:
        return await self._auth_stub.GetMetadata(mcp_pb2.GetMetadataRequest())


async def demo(target: str = "127.0.0.1:50051") -> None:
    client = MCPGrpcClient.insecure(target)
    await client.initialize(
        mcp_pb2.InitializeRequest(
            protocol_version="2025-06-18",
            capabilities=mcp_pb2.CapabilitySet(values=_struct({"sampling": {}, "roots": {"listChanged": True}})),
            client_info=mcp_pb2.ClientInfo(name="py-demo", title="Python Demo", version="0.1.0"),
        )
    )
    tools = await client.list_tools()
    print("tools:", [t.name for t in tools.tools])
    result = await client.call_tool("echo", {"echo": "hello from python"}, progress_callback=lambda p: print("progress", p))
    print("result:", result)
    await client.shutdown()
    await client.close()


if __name__ == "__main__":
    asyncio.run(demo())
