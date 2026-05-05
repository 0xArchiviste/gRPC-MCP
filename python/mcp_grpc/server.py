from __future__ import annotations

import asyncio
import datetime as dt
from collections.abc import AsyncIterator
from typing import Any

import grpc
from google.protobuf import struct_pb2, timestamp_pb2

from .auth import AsyncAuthInterceptor, AuthContext
from .generated import mcp_pb2, mcp_pb2_grpc


def _struct(data: dict[str, Any]) -> struct_pb2.Struct:
    s = struct_pb2.Struct()
    s.update(data)
    return s


def create_default_backend() -> dict[str, Any]:
    return {
        "tools": [
            mcp_pb2.Tool(
                name="echo",
                description="Echoes provided value",
                input_schema=_struct(
                    {
                        "type": "object",
                        "properties": {
                            "echo": {"type": "string"},
                        },
                    }
                ),
            )
        ],
        "resources": {
            "memory://welcome": mcp_pb2.ReadResourceResponse(
                contents=[
                    mcp_pb2.Content(
                        text=mcp_pb2.TextContent(
                            text="Welcome from Python MCP gRPC server",
                            mime_type="text/plain",
                        )
                    )
                ]
            )
        },
        "prompts": {
            "hello": mcp_pb2.GetPromptResponse(
                description="Simple hello prompt",
                messages=[mcp_pb2.Content(text=mcp_pb2.TextContent(text="Hello from python prompt", mime_type="text/plain"))],
            )
        },
    }


class _MCPServicer(mcp_pb2_grpc.MCPServicer):
    def __init__(self, backend: dict[str, Any]) -> None:
        self.backend = backend
        self._sessions: set[str] = set()

    async def Initialize(self, request: mcp_pb2.InitializeRequest, context: grpc.aio.ServicerContext) -> mcp_pb2.InitializeResponse:
        session = f"py-{int(dt.datetime.now(tz=dt.timezone.utc).timestamp() * 1000)}"
        self._sessions.add(session)
        return mcp_pb2.InitializeResponse(
            protocol_version=request.protocol_version or "2025-06-18",
            capabilities=mcp_pb2.CapabilitySet(
                values=_struct(
                    {
                        "tools": {"listChanged": True},
                        "resources": {"subscribe": True, "listChanged": True},
                        "prompts": {"listChanged": True},
                    }
                )
            ),
            server_info=mcp_pb2.ServerInfo(name="mcp-grpc-python", title="MCP gRPC Python Server", version="0.1.0"),
            instructions="Send notifications/initialized on Connect stream after Initialize.",
            session_id=session,
        )

    async def Connect(
        self, request_iterator: AsyncIterator[mcp_pb2.Envelope], context: grpc.aio.ServicerContext
    ) -> AsyncIterator[mcp_pb2.Envelope]:
        async for env in request_iterator:
            if env.method == "notifications/initialized" and env.HasField("notification"):
                continue
            if not env.HasField("request"):
                continue
            if env.method == "ping":
                yield mcp_pb2.Envelope(
                    method="ping",
                    response=mcp_pb2.JsonRpcResponse(
                        id=env.request.id,
                        result=_struct({"ok": True, "server": "python"}),
                    ),
                )
            else:
                yield mcp_pb2.Envelope(
                    method=env.method,
                    response=mcp_pb2.JsonRpcResponse(
                        id=env.request.id,
                        error=mcp_pb2.JsonRpcError(code=-32601, message="method not found"),
                    ),
                )

    async def ListTools(self, request: mcp_pb2.ListToolsRequest, context: grpc.aio.ServicerContext) -> mcp_pb2.ListToolsResponse:
        return mcp_pb2.ListToolsResponse(tools=self.backend["tools"])

    async def CallTool(
        self, request: mcp_pb2.CallToolRequest, context: grpc.aio.ServicerContext
    ) -> AsyncIterator[mcp_pb2.CallToolEvent]:
        if request.name != "echo":
            yield mcp_pb2.CallToolEvent(error=mcp_pb2.JsonRpcError(code=-32601, message="unknown tool"))
            return
        yield mcp_pb2.CallToolEvent(progress=mcp_pb2.CallToolProgress(percentage=50, message="halfway"))
        value = "ok"
        if request.arguments and "echo" in request.arguments.fields:
            value = request.arguments.fields["echo"].string_value or str(request.arguments.fields["echo"])
        yield mcp_pb2.CallToolEvent(
            result=mcp_pb2.CallToolResult(
                content=[mcp_pb2.Content(text=mcp_pb2.TextContent(text=value, mime_type="text/plain"))],
            )
        )

    async def ListResources(
        self, request: mcp_pb2.ListResourcesRequest, context: grpc.aio.ServicerContext
    ) -> mcp_pb2.ListResourcesResponse:
        items = [
            mcp_pb2.Resource(uri=uri, name=uri, description="In-memory resource", mime_type="text/plain")
            for uri in self.backend["resources"].keys()
        ]
        return mcp_pb2.ListResourcesResponse(resources=items)

    async def ReadResource(self, request: mcp_pb2.ReadResourceRequest, context: grpc.aio.ServicerContext) -> mcp_pb2.ReadResourceResponse:
        if request.uri not in self.backend["resources"]:
            await context.abort(grpc.StatusCode.NOT_FOUND, "resource not found")
        return self.backend["resources"][request.uri]

    async def SubscribeResource(
        self, request: mcp_pb2.SubscribeResourceRequest, context: grpc.aio.ServicerContext
    ) -> AsyncIterator[mcp_pb2.ResourceEvent]:
        resource = self.backend["resources"].get(request.uri)
        if resource is None:
            await context.abort(grpc.StatusCode.NOT_FOUND, "resource not found")
        ts = timestamp_pb2.Timestamp()
        ts.GetCurrentTime()
        yield mcp_pb2.ResourceEvent(uri=request.uri, at=ts, update=resource)

    async def ListPrompts(self, request: mcp_pb2.ListPromptsRequest, context: grpc.aio.ServicerContext) -> mcp_pb2.ListPromptsResponse:
        prompts = [mcp_pb2.Prompt(name=name, description="In-memory prompt") for name in self.backend["prompts"].keys()]
        return mcp_pb2.ListPromptsResponse(prompts=prompts)

    async def GetPrompt(self, request: mcp_pb2.GetPromptRequest, context: grpc.aio.ServicerContext) -> mcp_pb2.GetPromptResponse:
        prompt = self.backend["prompts"].get(request.name)
        if prompt is None:
            await context.abort(grpc.StatusCode.NOT_FOUND, "prompt not found")
        return prompt

    async def Complete(self, request: mcp_pb2.CompleteRequest, context: grpc.aio.ServicerContext) -> mcp_pb2.CompleteResponse:
        base = request.value or "value"
        return mcp_pb2.CompleteResponse(values=[f"{base}-1", f"{base}-2"], total=2, has_more=False)

    async def Ping(self, request: mcp_pb2.PingRequest, context: grpc.aio.ServicerContext) -> mcp_pb2.PingResponse:
        ts = timestamp_pb2.Timestamp()
        ts.GetCurrentTime()
        return mcp_pb2.PingResponse(server_time=ts)

    async def Shutdown(self, request: mcp_pb2.ShutdownRequest, context: grpc.aio.ServicerContext) -> mcp_pb2.ShutdownResponse:
        return mcp_pb2.ShutdownResponse(accepted=True)


class _AuthDiscoveryServicer(mcp_pb2_grpc.AuthDiscoveryServicer):
    def __init__(self, resource: str) -> None:
        self.resource = resource

    async def GetMetadata(
        self, request: mcp_pb2.GetMetadataRequest, context: grpc.aio.ServicerContext
    ) -> mcp_pb2.ProtectedResourceMetadata:
        return mcp_pb2.ProtectedResourceMetadata(
            resource=self.resource,
            authorization_servers=["https://issuer.example.com"],
            scopes_supported=["mcp:tools.call", "mcp:tools.list", "mcp:resources.read", "mcp:resources.subscribe"],
            jwks_uri="https://issuer.example.com/.well-known/jwks.json",
            bearer_methods_supported=["header"],
        )


class MCPGrpcServer:
    def __init__(
        self,
        *,
        backend: dict[str, Any] | None = None,
        auth_context: AuthContext | None = None,
        sdk_server: Any | None = None,
    ) -> None:
        # sdk_server is accepted to support wrapping mcp.server.Server in real deployments.
        self.sdk_server = sdk_server
        self.backend = backend or create_default_backend()
        interceptors = [AsyncAuthInterceptor(auth_context)] if auth_context else []
        self._server = grpc.aio.server(interceptors=interceptors)
        mcp_pb2_grpc.add_MCPServicer_to_server(_MCPServicer(self.backend), self._server)
        mcp_pb2_grpc.add_AuthDiscoveryServicer_to_server(_AuthDiscoveryServicer("mcp-grpc://python"), self._server)

    async def start(self, bind: str) -> None:
        self._server.add_insecure_port(bind)
        await self._server.start()

    async def wait(self) -> None:
        await self._server.wait_for_termination()

    async def stop(self, grace: float = 0.0) -> None:
        await self._server.stop(grace)


async def serve_forever(bind: str = "127.0.0.1:50052") -> None:
    srv = MCPGrpcServer()
    await srv.start(bind)
    await srv.wait()


if __name__ == "__main__":
    asyncio.run(serve_forever())
