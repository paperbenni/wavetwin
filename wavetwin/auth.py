"""Access-key authentication, signed session cookie and ASGI middleware."""

from __future__ import annotations

import hashlib
import hmac
from html import escape
from urllib.parse import parse_qsl, quote, urlencode, urlsplit

from starlette.datastructures import Headers
from starlette.responses import JSONResponse, RedirectResponse
from starlette.types import ASGIApp, Receive, Scope, Send

COOKIE_NAME = "wavetwin_session"
COOKIE_MAX_AGE = 7 * 24 * 60 * 60
_SESSION_LABEL = b"wavetwin-session-v1"


def keys_match(candidate: str | None, expected: str) -> bool:
    """Compare an access key in constant time."""
    if candidate is None:
        return False
    return hmac.compare_digest(candidate.encode("utf-8"), expected.encode("utf-8"))


def session_value(secret: bytes) -> str:
    """Return the signed session cookie value for this server process."""
    return hmac.new(secret, _SESSION_LABEL, hashlib.sha256).hexdigest()


def build_session_cookie(
    secret: bytes,
    *,
    clear: bool = False,
    cookie_name: str = COOKIE_NAME,
    max_age: int = COOKIE_MAX_AGE,
) -> str:
    """Build a Set-Cookie value for the session cookie."""
    value = "" if clear else session_value(secret)
    age = 0 if clear else max_age
    return f"{cookie_name}={value}; HttpOnly; SameSite=Lax; Path=/; Max-Age={age}"


def has_valid_session(
    cookie_header: str | None,
    secret: bytes,
    *,
    cookie_name: str = COOKIE_NAME,
) -> bool:
    """Return whether the Cookie header carries this server's signed session."""
    if not cookie_header:
        return False
    expected = session_value(secret)
    for part in cookie_header.split(";"):
        if "=" not in part:
            continue
        name, value = part.split("=", 1)
        if name.strip() == cookie_name:
            return hmac.compare_digest(value.strip(), expected)
    return False


def sanitize_next(value: str | None) -> str:
    """Allow only safe local absolute paths for post-login redirects."""
    if not value:
        return "/"
    if not value.startswith("/") or value.startswith("//"):
        return "/"
    if "\\" in value:
        return "/"
    if any(ord(character) < 32 or ord(character) == 127 for character in value):
        return "/"
    parsed = urlsplit(value)
    if parsed.scheme or parsed.netloc:
        return "/"
    return value


def origin_allowed(origin: str | None, host: str | None) -> bool:
    """Return whether an Origin header matches the request Host header.

    A missing Origin header is allowed. Present headers must have the same
    hostname and effective port as the Host header.
    """
    if origin is None:
        return True
    if not host:
        return False
    try:
        parsed_origin = urlsplit(origin)
    except ValueError:
        return False
    if parsed_origin.scheme not in {"http", "https"}:
        return False
    if parsed_origin.username is not None or parsed_origin.password is not None:
        return False
    if parsed_origin.path not in {"", "/"} or parsed_origin.query or parsed_origin.fragment:
        return False
    origin_hostname = parsed_origin.hostname
    if not origin_hostname:
        return False
    default_port = 443 if parsed_origin.scheme == "https" else 80
    try:
        origin_port = parsed_origin.port or default_port
    except ValueError:
        return False
    try:
        parsed_host = urlsplit("//" + host)
        host_hostname = parsed_host.hostname
        host_port = parsed_host.port or default_port
    except ValueError:
        return False
    if not host_hostname:
        return False
    return origin_hostname.lower() == host_hostname.lower() and origin_port == host_port


def render_login_page(*, next_path: str = "/", error: str | None = None) -> str:
    """Render a self-contained plain HTML login form without external assets."""
    safe_next = escape(sanitize_next(next_path), quote=True)
    error_html = f'<p class="error" role="alert">{escape(error)}</p>' if error else ""
    return f"""<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Wave Twin login</title>
<style>
  body {{
    margin: 0;
    padding: 24px;
    background: #f5f5f4;
    color: #1f2937;
    font-family: system-ui, -apple-system, "Segoe UI", sans-serif;
  }}
  main {{
    max-width: 380px;
    margin: 10vh auto 0;
    padding: 24px;
    background: #ffffff;
    border: 1px solid #e5e7eb;
    border-radius: 8px;
  }}
  h1 {{ font-size: 1.5rem; margin: 0 0 8px; }}
  p {{ line-height: 1.45; }}
  label {{ display: block; margin: 16px 0 6px; font-size: 0.9rem; }}
  input {{
    width: 100%;
    box-sizing: border-box;
    padding: 10px;
    font-size: 1rem;
    border: 1px solid #d1d5db;
    border-radius: 6px;
  }}
  button {{
    width: 100%;
    margin-top: 14px;
    padding: 10px 12px;
    font-size: 1rem;
    color: #ffffff;
    background: #1f2937;
    border: 0;
    border-radius: 6px;
    cursor: pointer;
  }}
  .error {{
    margin: 12px 0 0;
    padding: 10px;
    color: #991b1b;
    background: #fef2f2;
    border: 1px solid #fecaca;
    border-radius: 6px;
    font-size: 0.9rem;
  }}
  .hint {{ color: #4b5563; font-size: 0.9rem; }}
</style>
</head>
<body>
<main>
  <h1>Wave Twin</h1>
  <p>Enter the access key printed by the command that started the server.</p>
  {error_html}
  <form method="post" action="/login">
    <input type="hidden" name="next" value="{safe_next}">
    <label for="access-key">Access key</label>
    <input id="access-key" name="key" type="password" autocomplete="off"
           autocapitalize="off" spellcheck="false" required autofocus>
    <button type="submit">Unlock</button>
  </form>
  <p class="hint">The key is part of the address printed in the terminal.</p>
</main>
</body>
</html>
"""


class AuthMiddleware:
    """ASGI gate for pages, data routes, audio streaming and websocket traffic."""

    def __init__(
        self,
        app: ASGIApp,
        *,
        access_key: str | None,
        session_secret: bytes,
        cookie_name: str = COOKIE_NAME,
        max_age: int = COOKIE_MAX_AGE,
    ) -> None:
        self.app = app
        self.access_key = access_key
        self.session_secret = session_secret
        self.cookie_name = cookie_name
        self.max_age = max_age

    def _cookie_header(self, *, clear: bool = False) -> str:
        return build_session_cookie(
            self.session_secret,
            clear=clear,
            cookie_name=self.cookie_name,
            max_age=self.max_age,
        )

    @staticmethod
    def _is_public(path: str) -> bool:
        return path in {"/login", "/healthz", "/favicon.ico"} or path.startswith("/_nicegui/")

    @staticmethod
    def _is_data_request(path: str, method: str) -> bool:
        if method not in {"GET", "HEAD"}:
            return True
        if path.startswith("/_nicegui_ws"):
            return True
        return path.startswith("/libraries/") and path.endswith("/audio")

    async def _deny(
        self, scope: Scope, receive: Receive, send: Send, status_code: int, detail: str
    ) -> None:
        if scope["type"] == "websocket":
            await send({"type": "websocket.close", "code": 1008})
            return
        response = JSONResponse({"detail": detail}, status_code=status_code)
        await response(scope, receive, send)

    async def __call__(self, scope: Scope, receive: Receive, send: Send) -> None:
        scope_type = scope.get("type")
        if scope_type not in {"http", "websocket"}:
            await self.app(scope, receive, send)
            return
        headers = Headers(scope=scope)
        path = str(scope.get("path") or "")

        if path.startswith("/_nicegui_ws"):
            origin = headers.get("origin")
            if origin is not None and not origin_allowed(origin, headers.get("host")):
                await self._deny(scope, receive, send, 403, "Origin not allowed")
                return

        if self.access_key is None:
            await self.app(scope, receive, send)
            return

        method = str(scope.get("method") or "GET").upper()
        query = str(scope.get("query_string", b"").decode("latin-1"))
        params = parse_qsl(query, keep_blank_values=True)

        if scope_type == "http" and method in {"GET", "HEAD"}:
            key_values = [value for name, value in params if name == "key"]
            if key_values and keys_match(key_values[-1], self.access_key):
                remaining = [(name, value) for name, value in params if name != "key"]
                location = path or "/"
                if remaining:
                    location += "?" + urlencode(remaining)
                response = RedirectResponse(location, status_code=303)
                response.headers.append("set-cookie", self._cookie_header())
                await response(scope, receive, send)
                return

        if self._is_public(path):
            await self.app(scope, receive, send)
            return

        if has_valid_session(
            headers.get("cookie"),
            self.session_secret,
            cookie_name=self.cookie_name,
        ):
            await self.app(scope, receive, send)
            return

        if scope_type == "websocket":
            await send({"type": "websocket.close", "code": 1008})
            return
        if self._is_data_request(path, method):
            response = JSONResponse({"detail": "Authentication required"}, status_code=401)
            await response(scope, receive, send)
            return
        if method in {"GET", "HEAD"}:
            remaining = [(name, value) for name, value in params if name != "key"]
            next_path = path or "/"
            if remaining:
                next_path += "?" + urlencode(remaining)
            next_path = sanitize_next(next_path)
            location = "/login?next=" + quote(next_path, safe="")
            response = RedirectResponse(location, status_code=303)
            await response(scope, receive, send)
            return
        response = JSONResponse({"detail": "Authentication required"}, status_code=401)
        await response(scope, receive, send)
