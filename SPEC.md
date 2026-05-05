# MCP gRPC Transport Extension (Draft)

This document defines a gRPC transport extension for the Model Context Protocol (MCP) compatible with MCP `2025-06-18`.

## 1. Scope

This extension defines:

- a hybrid transport mapping (typed RPCs + generic envelope stream),
- session and protocol metadata propagation,
- authentication and authorization behavior,
- error and cancellation semantics,
- resumability behavior for broken streams,
- conformance expectations.

This extension does **not** replace stdio transport. It is intended for remote/networked deployments where HTTP/2 multiplexing and binary framing improve throughput and latency.

## 2. Normative references

- MCP base protocol and lifecycle:
  - <https://modelcontextprotocol.io/specification/2025-06-18/basic>
  - <https://modelcontextprotocol.io/specification/2025-06-18/basic/lifecycle>
  - <https://modelcontextprotocol.io/specification/2025-06-18/basic/transports>
- MCP authorization:
  - <https://modelcontextprotocol.io/specification/2025-06-18/basic/authorization>
- JSON-RPC 2.0:
  - <https://www.jsonrpc.org/specification>

## 3. Transport model

The protocol defines `mcp.v1.MCP` with:

- typed hot-path methods (`Initialize`, `ListTools`, `CallTool`, etc.),
- a bidirectional fallback stream (`Connect`) carrying raw JSON-RPC-shaped envelopes.

### 3.1 Why hybrid

Typed methods minimize parse overhead for common operations.
`Connect` guarantees forward compatibility for methods not represented in the current `.proto` and supports bidirectional traffic expected by MCP.

## 4. Lifecycle mapping

1. Client calls `Initialize`.
2. Server returns negotiated protocol version and capabilities.
3. Client opens `Connect` stream and sends `notifications/initialized` as an `Envelope`.
4. Client and server exchange typed RPCs and/or envelopes during operation.
5. Shutdown is graceful either by:
   - half-closing `Connect`, or
   - calling explicit `Shutdown`.

## 5. Metadata mapping

For all calls after successful `Initialize`:

- `mcp-protocol-version` (required)
- `mcp-session-id` (required when server issues one)
- `mcp-resume-cursor` (optional, for stream resume)

Servers MAY reject requests missing required headers with `INVALID_ARGUMENT` or `FAILED_PRECONDITION`.

## 6. Authentication and authorization

### 6.1 Supported modes

- `bearer`: `authorization: Bearer <token>`
- `mtls`: TLS client certificate
- `apikey`: `x-mcp-api-key: <token>`
- `peer`: local Unix-socket peer credentials

Servers MAY enable multiple modes. For network use, clients SHOULD support bearer.

### 6.2 OAuth bearer requirements

- Access tokens MUST be scoped to the MCP resource indicator (RFC 8707).
- Servers MUST validate issuer, signature, expiry, and audience/resource.
- Missing/invalid token: gRPC status `UNAUTHENTICATED`.
- Insufficient scope: gRPC status `PERMISSION_DENIED`.

### 6.3 Auth discovery

`mcp.v1.AuthDiscovery/GetMetadata` returns OAuth Protected Resource Metadata-like fields needed for client bootstrapping. This method SHOULD be callable without bearer auth.

### 6.4 Server-side policy

Servers enforce required scopes per method using a policy map keyed by full gRPC method name (for example `/mcp.v1.MCP/CallTool`).

## 7. Message mapping rules

### 7.1 Typed RPCs

Typed methods SHOULD map 1:1 with common MCP operations:

- Initialize / Ping / Shutdown
- tools: list + call (server-streaming progress + terminal result)
- resources: list + read + subscribe (streamed updates)
- prompts: list + get
- completion

Typed payload bodies use `google.protobuf.Struct` for extensibility.

### 7.2 Envelope stream

`Connect(stream Envelope) returns (stream Envelope)` MUST carry:

- `notifications/initialized`
- future/unknown methods
- server->client requests and notifications (for sampling/elicitation/roots patterns)
- optional generic request/response exchange

Envelope ID values are opaque strings; request/response pairing follows JSON-RPC semantics.

## 8. Cancellation and timeouts

- Cancelling a gRPC call maps to MCP cancellation semantics for the affected request.
- Clients SHOULD set request deadlines.
- Servers SHOULD produce progress events for long-running tool calls.
- A stream disconnection MUST NOT be interpreted as request cancellation by itself.

## 9. Error mapping

JSON-RPC errors are preserved in typed error payloads and in envelopes.
gRPC status is authoritative only for transport/auth/channel errors.

Recommended non-normative mapping:

- `-32600` -> `INVALID_ARGUMENT`
- `-32601` -> `UNIMPLEMENTED`
- `-32602` -> `INVALID_ARGUMENT`
- `-32603` -> `INTERNAL`

## 10. Resumability

Servers MAY emit monotonic stream event IDs in `Envelope.event_id`.
Clients MAY reconnect with `mcp-resume-cursor`.
Servers MAY replay from that cursor within retention limits.

## 11. Conformance profile

An implementation claiming conformance MUST:

1. implement `Initialize` + `Connect`,
2. enforce MCP protocol version metadata after initialization,
3. support at least one auth mode and document it,
4. support `CallTool` streaming with at least one progress event path,
5. preserve JSON-RPC IDs and message directionality in `Connect`.

Recommended:

- support bearer auth and mTLS,
- expose `AuthDiscovery`,
- support reconnection via `mcp-resume-cursor`.

## 12. Backwards compatibility

This extension coexists with stdio and Streamable HTTP MCP transports.
It does not alter MCP method names, capabilities, or lifecycle semantics.
Bridges MAY translate between gRPC and Streamable HTTP representations.
