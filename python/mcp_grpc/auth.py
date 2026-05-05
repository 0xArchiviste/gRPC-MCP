from __future__ import annotations

import dataclasses
import time
from collections.abc import Callable, Mapping
from typing import Any

import grpc
import httpx
import jwt


@dataclasses.dataclass(slots=True)
class Principal:
    subject: str
    method: str
    issuer: str | None = None
    scopes: set[str] = dataclasses.field(default_factory=set)
    raw_claims: dict[str, Any] = dataclasses.field(default_factory=dict)


@dataclasses.dataclass(slots=True)
class AuthPolicy:
    method: str
    required_scopes: list[str]


class JWTVerifier:
    """Verifies bearer tokens against JWKS with in-memory TTL cache."""

    def __init__(self, jwks_uri: str, *, issuer: str | None = None, audience: str | None = None, ttl_seconds: int = 300):
        self.jwks_uri = jwks_uri
        self.issuer = issuer
        self.audience = audience
        self.ttl_seconds = ttl_seconds
        self._expires_at = 0.0
        self._jwks: dict[str, Any] | None = None

    async def _get_jwks(self) -> dict[str, Any]:
        if self._jwks is not None and time.time() < self._expires_at:
            return self._jwks
        async with httpx.AsyncClient(timeout=5.0) as client:
            resp = await client.get(self.jwks_uri)
            resp.raise_for_status()
            self._jwks = resp.json()
            self._expires_at = time.time() + self.ttl_seconds
            return self._jwks

    async def verify(self, token: str) -> Principal:
        jwks = await self._get_jwks()
        signing_key = jwt.PyJWKClient(self.jwks_uri).get_signing_key_from_jwt(token)
        claims = jwt.decode(
            token,
            signing_key.key,
            algorithms=["RS256", "RS384", "RS512", "ES256", "ES384", "ES512", "PS256", "PS384", "PS512", "EdDSA"],
            audience=self.audience,
            issuer=self.issuer,
            options={"verify_aud": self.audience is not None, "verify_iss": self.issuer is not None},
        )
        scope_field = claims.get("scope", "")
        scopes = set(scope_field.split()) if isinstance(scope_field, str) else set()
        scp = claims.get("scp", [])
        if isinstance(scp, list):
            scopes.update(str(s) for s in scp)
        return Principal(
            subject=str(claims.get("sub", "")),
            method="bearer",
            issuer=str(claims.get("iss", "")) if claims.get("iss") else None,
            scopes=scopes,
            raw_claims=claims | {"_jwks_ktys": [k.get("kty") for k in jwks.get("keys", [])]},
        )


class AuthContext:
    """Simple identity provider used by server methods."""

    def __init__(
        self,
        *,
        verifier: JWTVerifier | None = None,
        api_keys: Mapping[str, str] | None = None,
        bearer_tokens: Mapping[str, str] | None = None,
        allow_insecure: bool = False,
        policies: Mapping[str, AuthPolicy] | None = None,
    ) -> None:
        self.verifier = verifier
        self.api_keys = dict(api_keys or {})
        self.bearer_tokens = dict(bearer_tokens or {})
        self.allow_insecure = allow_insecure
        self.policies = dict(policies or {})

    async def authenticate(self, metadata: Mapping[str, str], peer: str) -> Principal:
        auth = metadata.get("authorization", "")
        if auth.lower().startswith("bearer "):
            token = auth.split(" ", 1)[1].strip()
            if self.verifier:
                return await self.verifier.verify(token)
            subject = self.bearer_tokens.get(token)
            if subject:
                return Principal(subject=subject, method="bearer", scopes={"mcp:*"})
            raise PermissionError("bearer verifier is not configured")

        apikey = metadata.get("x-mcp-api-key", "")
        if apikey:
            sub = self.api_keys.get(apikey)
            if not sub:
                raise PermissionError("invalid api key")
            return Principal(subject=sub, method="apikey", scopes={"mcp:*"})

        if peer.startswith("unix:"):
            return Principal(subject=peer, method="peer", scopes={"mcp:*"})

        if self.allow_insecure:
            return Principal(subject="anonymous", method="none", scopes={"mcp:*"})

        raise PermissionError("missing authentication")

    def authorize(self, method: str, principal: Principal) -> None:
        policy = self.policies.get(method)
        if not policy:
            return
        if "mcp:*" in principal.scopes:
            return
        missing = [scope for scope in policy.required_scopes if scope not in principal.scopes]
        if missing:
            raise PermissionError(f"missing required scopes: {', '.join(missing)}")


class AsyncAuthInterceptor(grpc.aio.ServerInterceptor):
    def __init__(self, auth: AuthContext) -> None:
        self._auth = auth

    async def intercept_service(self, continuation, handler_call_details):
        handler = await continuation(handler_call_details)
        if handler is None:
            return None

        method = handler_call_details.method
        if method.endswith("/GetMetadata"):
            return handler

        async def _authenticate(context: grpc.aio.ServicerContext) -> Principal:
            md = {k: v for k, v in context.invocation_metadata()}
            principal = await self._auth.authenticate(md, context.peer())
            self._auth.authorize(method, principal)
            return principal

        if handler.unary_unary:
            unary = handler.unary_unary

            async def new_unary_unary(request, context):
                await _authenticate(context)
                return await unary(request, context)

            return grpc.unary_unary_rpc_method_handler(
                new_unary_unary,
                request_deserializer=handler.request_deserializer,
                response_serializer=handler.response_serializer,
            )

        if handler.unary_stream:
            unary_stream = handler.unary_stream

            async def new_unary_stream(request, context):
                await _authenticate(context)
                async for item in unary_stream(request, context):
                    yield item

            return grpc.unary_stream_rpc_method_handler(
                new_unary_stream,
                request_deserializer=handler.request_deserializer,
                response_serializer=handler.response_serializer,
            )

        if handler.stream_stream:
            stream_stream = handler.stream_stream

            async def new_stream_stream(request_iterator, context):
                await _authenticate(context)
                async for item in stream_stream(request_iterator, context):
                    yield item

            return grpc.stream_stream_rpc_method_handler(
                new_stream_stream,
                request_deserializer=handler.request_deserializer,
                response_serializer=handler.response_serializer,
            )

        return handler


class _BearerMetadataPlugin(grpc.AuthMetadataPlugin):
    def __init__(self, token_source: Callable[[], str]) -> None:
        self._token_source = token_source

    def __call__(self, context, callback):
        callback((("authorization", f"Bearer {self._token_source()}"),), None)


def from_bearer(token_source: Callable[[], str]) -> grpc.CallCredentials:
    return grpc.metadata_call_credentials(_BearerMetadataPlugin(token_source))


def from_api_key(api_key: str) -> grpc.CallCredentials:
    class _APIKeyPlugin(grpc.AuthMetadataPlugin):
        def __call__(self, context, callback):
            callback((("x-mcp-api-key", api_key),), None)

    return grpc.metadata_call_credentials(_APIKeyPlugin())


def from_mtls(root_certificates: bytes | None = None, private_key: bytes | None = None, certificate_chain: bytes | None = None):
    return grpc.ssl_channel_credentials(
        root_certificates=root_certificates,
        private_key=private_key,
        certificate_chain=certificate_chain,
    )


def from_unix_socket(path: str) -> tuple[str, list[tuple[str, str]]]:
    return f"unix://{path}", []
