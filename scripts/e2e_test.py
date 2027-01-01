#!/usr/bin/env python3
"""End-to-end tests for notify-hub.

The script starts an isolated Docker Compose project and mock services on
the host: a webhook receiver, an IM push bridge and an SMTP server. It then
exercises the public HTTP API and verifies that webhook, IM push bridge and
email deliveries really reached the mocks.

Requirements:
    - Docker Engine with Docker Compose v2
    - Python 3.8+
    - notify-hub:e2e image, or pass --build

Examples:
    python3 scripts/e2e_test.py
    python3 scripts/e2e_test.py --build
    python3 scripts/e2e_test.py --keep
"""

import argparse
import base64
import email
import email.header
import hashlib
import http.cookiejar
import json
import os
import re
import secrets
import shutil
import socket
import struct
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from socketserver import StreamRequestHandler, ThreadingTCPServer

ROOT = Path(__file__).resolve().parents[1]
PROJECT = "notify-hub-e2e"
IMAGE = "notify-hub:e2e"
IM_PUSH_SECRET = "e2e-bridge-secret-0123"
SEND_TIME_SUFFIX_RE = re.compile(r"\n发送时间：\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$")
SEND_TIME_LINE_RE = re.compile(r"\n发送时间：\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}")


def has_send_time_footer(text, expected_prefix):
    return (
        isinstance(text, str)
        and text.startswith(expected_prefix + "\n发送时间：")
        and bool(SEND_TIME_SUFFIX_RE.search(text))
    )

PROXY_VARS = (
    "http_proxy",
    "https_proxy",
    "no_proxy",
    "HTTP_PROXY",
    "HTTPS_PROXY",
    "NO_PROXY",
)

_DEFAULT_KEY = object()


class WebhookHandler(BaseHTTPRequestHandler):
    server_version = "notify-hub-e2e-webhook"

    def do_POST(self):
        length = int(self.headers.get("Content-Length", "0"))
        body = self.rfile.read(length)
        record = {
            "method": self.command,
            "path": self.path,
            "headers": dict(self.headers.items()),
            "body": body.decode("utf-8", "replace"),
        }
        with open(self.server.log_path, "a", encoding="utf-8") as fh:
            fh.write(json.dumps(record, ensure_ascii=False) + "\n")

        if self.path.startswith("/fail"):
            payload = b"upstream unavailable"
            self.send_response(503)
        else:
            payload = b'{"ok":true}'
            self.send_response(202)

        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)

    def log_message(self, _format, *args):
        pass


class IMPushBridgeHandler(BaseHTTPRequestHandler):
    server_version = "notify-hub-e2e-im-push-bridge"

    def do_POST(self):
        length = int(self.headers.get("Content-Length", "0"))
        body = self.rfile.read(length)
        headers = {name.lower(): value for name, value in self.headers.items()}
        record = {
            "method": self.command,
            "path": self.path,
            "headers": headers,
            "body": body.decode("utf-8", "replace"),
        }
        with open(self.server.log_path, "a", encoding="utf-8") as fh:
            fh.write(json.dumps(record, ensure_ascii=False) + "\n")

        if (
            self.path == "/api/dsh-im-push/send"
            and headers.get("x-push-secret") == self.server.secret
        ):
            status = 200
            payload = b'{"status":"confirmed","sent":true,"botId":"bot","targetId":"chat"}'
        else:
            status = 403
            payload = b'{"error":{"code":"forbidden","message":"invalid path or secret"}}'
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)

    def log_message(self, _format, *args):
        pass


class BarkHandler(BaseHTTPRequestHandler):
    server_version = "notify-hub-e2e-bark"

    def do_POST(self):
        length = int(self.headers.get("Content-Length", "0"))
        body = self.rfile.read(length)
        record = {
            "method": self.command,
            "path": self.path,
            "headers": {name.lower(): value for name, value in self.headers.items()},
            "body": body.decode("utf-8", "replace"),
        }
        with open(self.server.log_path, "a", encoding="utf-8") as fh:
            fh.write(json.dumps(record, ensure_ascii=False) + "\n")

        if self.path == "/push":
            status = 200
            payload = b'{"code":200,"message":"success","timestamp":1766932800}'
        else:
            status = 404
            payload = b'{"code":404,"message":"not found"}'
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)

    def log_message(self, _format, *args):
        pass


def smtp_address(command):
    start = command.find(b"<")
    end = command.find(b">", start + 1)
    if start >= 0 and end > start:
        return command[start + 1 : end].decode("utf-8", "replace")
    _, _, value = command.partition(b":")
    return value.strip().decode("utf-8", "replace")


class SMTPHandler(StreamRequestHandler):
    wbufsize = 0

    def handle(self):
        self.wfile.write(b"220 mock-smtp ESMTP\r\n")
        envelope = {"from": "", "to": []}
        in_data = False
        data_lines = []

        while True:
            line = self.rfile.readline()
            if not line:
                break

            if in_data:
                if line == b".\r\n":
                    record = dict(envelope)
                    record["data"] = b"".join(data_lines).decode("utf-8", "replace")
                    with open(self.server.log_path, "a", encoding="utf-8") as fh:
                        fh.write(json.dumps(record, ensure_ascii=False) + "\n")
                    data_lines = []
                    in_data = False
                    self.wfile.write(b"250 OK\r\n")
                else:
                    data_lines.append(line)
                continue

            command = line.strip()
            upper = command.upper()
            if upper.startswith(b"EHLO") or upper.startswith(b"HELO"):
                self.wfile.write(b"250-localhost\r\n250 OK\r\n")
            elif upper.startswith(b"MAIL FROM:"):
                envelope["from"] = smtp_address(command)
                self.wfile.write(b"250 OK\r\n")
            elif upper.startswith(b"RCPT TO:"):
                envelope["to"].append(smtp_address(command))
                self.wfile.write(b"250 OK\r\n")
            elif upper == b"DATA":
                self.wfile.write(b"354 End data with <CR><LF>.<CR><LF>\r\n")
                in_data = True
            elif upper == b"RSET":
                envelope = {"from": "", "to": []}
                self.wfile.write(b"250 OK\r\n")
            elif upper == b"QUIT":
                self.wfile.write(b"221 Bye\r\n")
                break
            else:
                self.wfile.write(b"250 OK\r\n")


class QQMockState:
    """Thread-safe shared state for the mock QQ HTTP and WebSocket servers."""

    def __init__(self):
        self.lock = threading.Lock()
        self.token_requests = []
        self.gateway_requests = []
        self.identify_payloads = []
        self.send_requests = []
        self.active_ws = 0
        self.total_ws = 0
        self.fail_mode = False
        self.error_message = "mock platform error"

    def set_fail(self, fail_mode, message=None):
        with self.lock:
            self.fail_mode = bool(fail_mode)
            if message is not None:
                self.error_message = message

    def record(self, attr, value):
        with self.lock:
            getattr(self, attr).append(value)

    def ws_opened(self):
        with self.lock:
            self.active_ws += 1
            self.total_ws += 1

    def ws_closed(self):
        with self.lock:
            self.active_ws = max(0, self.active_ws - 1)

    def snapshot(self):
        with self.lock:
            return {
                "token_requests": [dict(item) for item in self.token_requests],
                "gateway_requests": [dict(item) for item in self.gateway_requests],
                "identify_payloads": [dict(item) for item in self.identify_payloads],
                "send_requests": [dict(item) for item in self.send_requests],
                "active_ws": self.active_ws,
                "total_ws": self.total_ws,
                "fail_mode": self.fail_mode,
            }


class QQMockHTTPHandler(BaseHTTPRequestHandler):
    server_version = "notify-hub-e2e-qq"

    def _read_json(self):
        length = int(self.headers.get("Content-Length", "0"))
        raw = self.rfile.read(length) if length else b""
        try:
            return json.loads(raw.decode("utf-8")) if raw else {}
        except json.JSONDecodeError:
            return {}

    def _send_json(self, status, payload):
        body = json.dumps(payload, ensure_ascii=False).encode("utf-8")
        self.send_response(status)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        path = urllib.parse.urlparse(self.path).path
        if path == "/gateway":
            self.server.state.record(
                "gateway_requests",
                {"authorization": self.headers.get("Authorization", "")},
            )
            self._send_json(
                200,
                {
                    "url": f"ws://{self.server.public_host}:{self.server.ws_port}/websocket",
                },
            )
            return
        self._send_json(404, {"code": 404, "message": "not found"})

    def do_POST(self):
        path = urllib.parse.urlparse(self.path).path
        body = self._read_json()
        if path == "/app/getAppAccessToken":
            self.server.state.record(
                "token_requests",
                {
                    "path": path,
                    "body": body,
                    "authorization": self.headers.get("Authorization", ""),
                },
            )
            self._send_json(
                200,
                {"access_token": "mock-access-token", "expires_in": 7200},
            )
            return

        match = None
        for kind, prefix in (("groups", "/v2/groups/"), ("users", "/v2/users/")):
            if path.startswith(prefix) and path.endswith("/messages"):
                target = path[len(prefix) : -len("/messages")]
                match = (kind, urllib.parse.unquote(target))
                break
        if match:
            kind, target_id = match
            self.server.state.record(
                "send_requests",
                {
                    "method": "POST",
                    "path": path,
                    "kind": kind,
                    "target_id": target_id,
                    "headers": {
                        "authorization": self.headers.get("Authorization", ""),
                        "content-type": self.headers.get("Content-Type", ""),
                    },
                    "body": body,
                },
            )
            with self.server.state.lock:
                fail_mode = self.server.state.fail_mode
                error_message = self.server.state.error_message
            if fail_mode:
                self._send_json(400, {"code": 22009, "message": error_message})
                return
            self._send_json(
                200,
                {
                    "id": "mock-qq-message",
                    "timestamp": "2026-12-31T00:00:00+08:00",
                },
            )
            return
        self._send_json(404, {"code": 404, "message": "not found"})

    def log_message(self, _format, *args):
        pass


class QQMockWebSocketHandler(StreamRequestHandler):
    """Minimal RFC6455 server implementing QQ gateway HELLO/IDENTIFY/READY."""

    def _send_frame(self, opcode, payload):
        header = bytearray([0x80 | opcode])
        length = len(payload)
        if length < 126:
            header.append(length)
        elif length < 65536:
            header.append(126)
            header.extend(struct.pack("!H", length))
        else:
            header.append(127)
            header.extend(struct.pack("!Q", length))
        self.wfile.write(bytes(header) + payload)
        self.wfile.flush()

    def _send_json(self, payload):
        self._send_frame(1, json.dumps(payload, ensure_ascii=False).encode("utf-8"))

    def _read_frame(self):
        first_two = self.rfile.read(2)
        if len(first_two) < 2:
            return None, b"", False
        b1, b2 = first_two[0], first_two[1]
        fin = bool(b1 & 0x80)
        opcode = b1 & 0x0F
        masked = bool(b2 & 0x80)
        length = b2 & 0x7F
        if length == 126:
            raw = self.rfile.read(2)
            if len(raw) < 2:
                return None, b"", False
            length = struct.unpack("!H", raw)[0]
        elif length == 127:
            raw = self.rfile.read(8)
            if len(raw) < 8:
                return None, b"", False
            length = struct.unpack("!Q", raw)[0]
        mask = self.rfile.read(4) if masked else b""
        payload = self.rfile.read(length)
        if len(payload) < length:
            return None, b"", False
        if masked:
            payload = bytes(
                byte ^ mask[index % 4] for index, byte in enumerate(payload)
            )
        return opcode, payload, fin

    def handle(self):
        request_line = self.rfile.readline()
        if not request_line:
            return
        headers = {}
        while True:
            line = self.rfile.readline()
            if not line or line in (b"\r\n", b"\n"):
                break
            name, _, value = line.decode("latin1").partition(":")
            headers[name.strip().lower()] = value.strip()
        key = headers.get("sec-websocket-key", "")
        accept = base64.b64encode(
            hashlib.sha1(
                (key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11").encode("ascii")
            ).digest()
        ).decode("ascii")
        self.wfile.write(
            (
                "HTTP/1.1 101 Switching Protocols\r\n"
                "Upgrade: websocket\r\n"
                "Connection: Upgrade\r\n"
                f"Sec-WebSocket-Accept: {accept}\r\n\r\n"
            ).encode("ascii")
        )
        self.wfile.flush()
        self.server.state.ws_opened()
        try:
            self._send_json({"op": 10, "d": {"heartbeat_interval": 45000}})
            while True:
                opcode, payload, _fin = self._read_frame()
                if opcode is None:
                    break
                if opcode == 8:
                    self._send_frame(8, payload[:2] if len(payload) >= 2 else b"")
                    break
                if opcode == 9:
                    self._send_frame(10, payload)
                    continue
                if opcode != 1:
                    continue
                try:
                    packet = json.loads(payload.decode("utf-8"))
                except (UnicodeDecodeError, json.JSONDecodeError):
                    continue
                if packet.get("op") == 1:
                    self._send_json({"op": 11})
                elif packet.get("op") == 2:
                    self.server.state.record("identify_payloads", packet.get("d", {}))
                    self._send_json(
                        {
                            "op": 0,
                            "s": 1,
                            "t": "READY",
                            "d": {
                                "session_id": "mock-session",
                                "user": {
                                    "id": "mock-bot",
                                    "username": "mock-bot",
                                    "bot": True,
                                },
                                "shard": [0, 1],
                            },
                        }
                    )
                elif packet.get("op") == 6:
                    self._send_json({"op": 0, "s": 2, "t": "RESUMED", "d": {}})
        except (BrokenPipeError, ConnectionResetError, OSError):
            pass
        finally:
            self.server.state.ws_closed()


class Mocks:
    def __init__(self, log_dir):
        self.log_dir = Path(log_dir)
        self.httpd = ThreadingHTTPServer(("0.0.0.0", 0), WebhookHandler)
        self.httpd.daemon_threads = True
        self.httpd.log_path = str(self.log_dir / "webhook.jsonl")

        self.im_push_httpd = ThreadingHTTPServer(("0.0.0.0", 0), IMPushBridgeHandler)
        self.im_push_httpd.daemon_threads = True
        self.im_push_httpd.log_path = str(self.log_dir / "im_push.jsonl")
        self.im_push_httpd.secret = IM_PUSH_SECRET

        self.bark_httpd = ThreadingHTTPServer(("0.0.0.0", 0), BarkHandler)
        self.bark_httpd.daemon_threads = True
        self.bark_httpd.log_path = str(self.log_dir / "bark.jsonl")

        self.smtpd = ThreadingTCPServer(("0.0.0.0", 0), SMTPHandler)
        self.smtpd.daemon_threads = True
        self.smtpd.allow_reuse_address = True
        self.smtpd.log_path = str(self.log_dir / "email.jsonl")

        self.qq_state = QQMockState()
        self.qq_wsd = ThreadingTCPServer(("0.0.0.0", 0), QQMockWebSocketHandler)
        self.qq_wsd.daemon_threads = True
        self.qq_wsd.allow_reuse_address = True
        self.qq_wsd.state = self.qq_state
        self.qq_httpd = ThreadingHTTPServer(("0.0.0.0", 0), QQMockHTTPHandler)
        self.qq_httpd.daemon_threads = True
        self.qq_httpd.state = self.qq_state
        self.qq_httpd.ws_port = self.qq_wsd.server_address[1]
        self.qq_httpd.public_host = "host.docker.internal"

        self.threads = []

    @property
    def http_port(self):
        return self.httpd.server_address[1]

    @property
    def im_push_port(self):
        return self.im_push_httpd.server_address[1]

    @property
    def bark_port(self):
        return self.bark_httpd.server_address[1]

    @property
    def smtp_port(self):
        return self.smtpd.server_address[1]

    @property
    def qq_http_port(self):
        return self.qq_httpd.server_address[1]

    @property
    def qq_ws_port(self):
        return self.qq_wsd.server_address[1]

    def start(self):
        for server in (
            self.httpd,
            self.im_push_httpd,
            self.bark_httpd,
            self.smtpd,
            self.qq_wsd,
            self.qq_httpd,
        ):
            thread = threading.Thread(target=server.serve_forever, daemon=True)
            thread.start()
            self.threads.append(thread)

    def stop(self):
        for server in (
            self.httpd,
            self.im_push_httpd,
            self.bark_httpd,
            self.smtpd,
            self.qq_wsd,
            self.qq_httpd,
        ):
            server.shutdown()
            server.server_close()


class APIClient:
    def __init__(self, base_url, api_key):
        self.base_url = base_url.rstrip("/")
        self.api_key = api_key

    def request(
        self,
        method,
        path,
        body=None,
        key=_DEFAULT_KEY,
        bearer=False,
        raw=None,
        timeout=20,
        extra_headers=None,
    ):
        headers = {}
        data = None
        if raw is not None:
            data = raw
            headers["Content-Type"] = "application/json"
        elif body is not None:
            data = json.dumps(body, ensure_ascii=False).encode("utf-8")
            headers["Content-Type"] = "application/json"
        if extra_headers:
            headers.update(extra_headers)

        if key is _DEFAULT_KEY:
            key = self.api_key
        if key:
            if bearer:
                headers["Authorization"] = "Bearer " + key
            else:
                headers["X-API-Key"] = key

        req = urllib.request.Request(
            self.base_url + path, data=data, headers=headers, method=method
        )
        try:
            with urllib.request.urlopen(req, timeout=timeout) as resp:
                payload = resp.read()
                status = resp.status
                response_headers = dict(resp.headers.items())
        except urllib.error.HTTPError as exc:
            payload = exc.read()
            status = exc.code
            response_headers = dict(exc.headers.items())

        parsed = None
        if payload:
            try:
                parsed = json.loads(payload)
            except json.JSONDecodeError:
                parsed = payload.decode("utf-8", "replace")

        return status, {name.lower(): value for name, value in response_headers.items()}, parsed


class SessionClient:
    """Cookie-aware client for the Web UI session endpoints."""

    def __init__(self, base_url):
        self.base_url = base_url.rstrip("/")
        self.jar = http.cookiejar.CookieJar()
        self.opener = urllib.request.build_opener(
            urllib.request.HTTPCookieProcessor(self.jar)
        )
        self.csrf = ""

    def request(self, method, path, body=None, use_csrf=True, timeout=20):
        headers = {"Accept": "application/json"}
        data = None
        if body is not None:
            data = json.dumps(body, ensure_ascii=False).encode("utf-8")
            headers["Content-Type"] = "application/json"
        if use_csrf and self.csrf and method not in ("GET", "HEAD", "OPTIONS"):
            headers["X-CSRF-Token"] = self.csrf
        req = urllib.request.Request(
            self.base_url + path, data=data, headers=headers, method=method
        )
        try:
            with self.opener.open(req, timeout=timeout) as resp:
                payload = resp.read()
                status = resp.status
                response_headers = dict(resp.headers.items())
        except urllib.error.HTTPError as exc:
            payload = exc.read()
            status = exc.code
            response_headers = dict(exc.headers.items())

        parsed = None
        if payload:
            try:
                parsed = json.loads(payload)
            except json.JSONDecodeError:
                parsed = payload.decode("utf-8", "replace")
        return status, {k.lower(): v for k, v in response_headers.items()}, parsed


def read_jsonl(path):
    path = Path(path)
    if not path.exists():
        return []
    records = []
    for line in path.read_text(encoding="utf-8").splitlines():
        if line.strip():
            records.append(json.loads(line))
    return records


class Suite:
    def __init__(self, client, mocks, mock_dir):
        self.client = client
        self.mocks = mocks
        self.mock_dir = Path(mock_dir)
        self.suffix = str(int(time.time()))
        self.title = f"功能测试-{self.suffix}"
        self.passed = 0
        self.failed = 0

    def check(self, name, condition, detail=""):
        if condition:
            self.passed += 1
            print(f"PASS  {name}", flush=True)
        else:
            self.failed += 1
            print(f"FAIL  {name}" + (f"  [{detail}]" if detail else ""), flush=True)

    def wait_for(self, description, predicate, timeout=10):
        deadline = time.time() + timeout
        while time.time() < deadline:
            if predicate():
                return True
            time.sleep(0.1)
        return False

    def create_channel(self, name, kind, config):
        return self.client.request(
            "POST",
            "/api/v1/channels",
            {"name": name, "type": kind, "config": config},
        )

    def create_sender(self, name, config):
        return self.client.request(
            "POST",
            "/api/v1/senders",
            {"name": name, "config": config},
        )

    def send(self, channels, title=None, severity="warning"):
        return self.client.request(
            "POST",
            "/api/v1/notifications",
            {
                "title": title or self.title,
                "content": "这是一条端到端功能测试通知。",
                "severity": severity,
                "metadata": {"env": "test", "suffix": self.suffix},
                "channels": channels,
            },
        )

    def create_route(self, application_id, name, channels, enabled=None):
        payload = {"application_id": application_id, "name": name, "channels": channels}
        if enabled is not None:
            payload["enabled"] = enabled
        return self.client.request("POST", "/api/v1/routes", payload)

    def create_send_key(self, application_id, route_id, name, expires_at=None):
        payload = {
            "application_id": application_id,
            "route_id": route_id,
            "name": name,
        }
        if expires_at is not None:
            payload["expires_at"] = expires_at
        return self.client.request("POST", "/api/v1/send-keys", payload)

    @staticmethod
    def send_via_key(client, title, content, severity="info", idempotency_key=None):
        headers = {"Idempotency-Key": idempotency_key} if idempotency_key else None
        return client.request(
            "POST",
            "/api/v1/notifications",
            {"title": title, "content": content, "severity": severity},
            extra_headers=headers,
        )

    def run(self):
        mock_host = "host.docker.internal"

        # 1. Health check, request ID and authentication.
        status, headers, body = self.client.request("GET", "/healthz", key=None)
        self.check(
            "healthz 无需鉴权返回 200",
            status == 200 and body == {"status": "ok"},
            f"{status} {body}",
        )
        status, _, body = self.client.request("GET", "/readyz", key=None)
        self.check(
            "readyz 无需鉴权返回 200",
            status == 200 and body == {"status": "ready"},
            f"{status} {body}",
        )
        self.check("响应包含 X-Request-ID", "x-request-id" in headers, str(headers))

        status, headers, body = self.client.request("GET", "/", key=None)
        self.check(
            "Web 管理台首页无需鉴权返回 200",
            status == 200
            and isinstance(body, str)
            and "notify-hub 管理台" in body
            and "<div id=\"app\">" in body,
            f"{status} {body}",
        )
        self.check(
            "Web 管理台响应包含 CSP",
            "default-src 'self'" in headers.get("content-security-policy", ""),
            str(headers),
        )
        for asset in ("/app.js", "/styles.css", "/favicon.svg"):
            status, _, body = self.client.request("GET", asset, key=None)
            self.check(
                f"Web 静态资源可访问 {asset}",
                status == 200 and isinstance(body, str) and len(body) > 0,
                f"{status} {len(body) if isinstance(body, str) else body}",
            )

        # 1.1 Web username/password login, forced password change and CSRF.
        session = SessionClient(self.client.base_url)
        status, _, body = session.request("GET", "/api/v1/session")
        self.check("未登录访问会话返回 401", status == 401, f"{status} {body}")
        status, headers, body = session.request(
            "POST",
            "/api/v1/session",
            {"username": "admin", "password": "notify-hub"},
        )
        self.check(
            "默认账号密码登录成功并要求改密",
            status == 200
            and isinstance(body, dict)
            and body.get("must_change_password") is True
            and bool(body.get("csrf_token")),
            f"{status} {body}",
        )
        cookie = headers.get("set-cookie", "")
        self.check(
            "会话 Cookie 为 HttpOnly 且 SameSite=Strict",
            "httponly" in cookie.lower() and "samesite=strict" in cookie.lower(),
            cookie,
        )
        session.csrf = (body or {}).get("csrf_token", "") if isinstance(body, dict) else ""
        status, _, body = session.request("GET", "/api/v1/channels")
        self.check(
            "未改密前业务接口返回 password_change_required",
            status == 403
            and isinstance(body, dict)
            and body.get("error", {}).get("code") == "password_change_required",
            f"{status} {body}",
        )
        status, _, body = session.request(
            "POST",
            "/api/v1/session/password",
            {"current_password": "notify-hub", "new_password": "e2e-admin-password-123"},
            use_csrf=False,
        )
        self.check(
            "改密缺少 CSRF 返回 403",
            status == 403
            and isinstance(body, dict)
            and body.get("error", {}).get("code") == "csrf_invalid",
            f"{status} {body}",
        )
        status, _, body = session.request(
            "POST",
            "/api/v1/session/password",
            {"current_password": "notify-hub", "new_password": "e2e-admin-password-123"},
        )
        self.check(
            "首次登录修改密码成功",
            status == 200
            and isinstance(body, dict)
            and body.get("must_change_password") is False,
            f"{status} {body}",
        )
        session.csrf = (body or {}).get("csrf_token", "") if isinstance(body, dict) else ""
        status, _, body = session.request("GET", "/api/v1/channels")
        self.check("改密后会话可访问渠道接口", status == 200, f"{status} {body}")

        # Admin API key is disabled by default (no admin keys exist yet).
        status, _, _ = self.client.request("GET", "/api/v1/channels", key=None)
        self.check("默认关闭管理员密钥：无 API Key 返回 401", status == 401, str(status))
        status, _, _ = self.client.request("GET", "/api/v1/channels", key="wrong-key")
        self.check("默认关闭管理员密钥：错误 API Key 返回 401", status == 401, str(status))

        # Create an administrator API key from the Web console session.
        status, _, body = session.request(
            "POST",
            "/api/v1/admin-keys",
            {"name": f"e2e-admin-{self.suffix}"},
        )
        admin_key = body.get("api_key") if isinstance(body, dict) else None
        self.check(
            "控制台创建管理员密钥返回 201 和一次性明文",
            status == 201
            and isinstance(admin_key, str)
            and admin_key.startswith("nh_admin_")
            and "key_hash" not in json.dumps(body),
            f"{status} keys={sorted(body.keys()) if isinstance(body, dict) else type(body).__name__}",
        )
        self.client.api_key = admin_key
        status, _, body = session.request("GET", "/api/v1/admin-keys")
        admin_key_items = body.get("items", []) if isinstance(body, dict) else []
        self.check(
            "管理员密钥列表不返回完整密钥",
            status == 200
            and admin_key not in json.dumps(body)
            and all("api_key" not in item for item in admin_key_items)
            and any(item.get("name") == f"e2e-admin-{self.suffix}" for item in admin_key_items),
            f"{status} {body}",
        )
        status, _, body = self.client.request("GET", "/api/v1/channels")
        self.check("管理员密钥访问渠道接口成功", status == 200, f"{status} {body}")
        status, _, body = self.client.request("GET", "/api/v1/channels", bearer=True)
        self.check("Authorization Bearer 鉴权成功", status == 200, f"{status} {body}")

        # 1.1 Application creation for send keys.
        app_name = f"e2e-app-{self.suffix}"
        status, _, body = self.client.request(
            "POST", "/api/v1/applications", {"name": app_name}
        )
        app_id = body.get("id") if isinstance(body, dict) else None
        self.check(
            "创建应用返回 201",
            status == 201 and isinstance(app_id, str) and body.get("name") == app_name,
            f"{status} {body}",
        )
        status, _, body = self.client.request("GET", "/api/v1/applications")
        app_items = body.get("items", []) if isinstance(body, dict) else []
        self.check(
            "应用列表包含新建应用",
            status == 200
            and any(
                item.get("id") == app_id and item.get("name") == app_name
                for item in app_items
            ),
            f"{status} {body}",
        )

        # 2. Channel validation and CRUD.
        status, _, body = self.create_channel(f"log-{self.suffix}", "log", {"level": "info"})
        self.check(
            "创建日志渠道返回 201",
            status == 201 and body.get("enabled") is True,
            f"{status} {body}",
        )
        log_id = body.get("id") if isinstance(body, dict) else None

        status, _, body = self.create_route(
            app_id,
            f"main-{self.suffix}",
            [{"channel_id": log_id, "min_severity": "info"}],
        )
        route_main_id = body.get("id") if isinstance(body, dict) else None
        self.check(
            "创建任务路由返回 201 且包含默认渠道元数据",
            status == 201
            and isinstance(route_main_id, str)
            and body.get("application_id") == app_id
            and body.get("enabled") is True
            and body.get("channels", [{}])[0].get("channel_id") == log_id
            and body.get("channels", [{}])[0].get("channel_name") == f"log-{self.suffix}"
            and body.get("channels", [{}])[0].get("min_severity") == "info"
            and "config" not in json.dumps(body),
            f"{status} {body}",
        )

        status, _, _ = self.create_channel(
            f"log-{self.suffix}", "log", {"level": "info"}
        )
        self.check("重复渠道名返回 409", status == 409, str(status))

        status, _, _ = self.create_channel(
            f"bad-log-{self.suffix}", "log", {"level": "verbose"}
        )
        self.check("非法日志级别返回 400", status == 400, str(status))

        status, _, _ = self.create_channel(
            f"bad-webhook-{self.suffix}", "webhook", {"url": "ftp://example.com"}
        )
        self.check("非法 Webhook URL 返回 400", status == 400, str(status))

        status, _, _ = self.create_channel(
            f"bad-header-{self.suffix}",
            "webhook",
            {
                "url": f"http://{mock_host}:{self.mocks.http_port}/ok",
                "headers": {"Bad Header": "value"},
            },
        )
        self.check("非法 Webhook 请求头返回 400", status == 400, str(status))

        status, _, _ = self.create_sender(
            f"bad-email-auth-{self.suffix}",
            {
                "host": "smtp.example.com",
                "port": 587,
                "username": "notify",
                "password": "secret",
                "from": "notify@example.com",
                "tls_mode": "none",
            },
        )
        self.check(
            "发信配置 tls_mode=none 配认证返回 400", status == 400, str(status)
        )

        status, _, body = self.create_sender(
            f"mock-smtp-{self.suffix}",
            {
                "host": mock_host,
                "port": self.mocks.smtp_port,
                "from": "Notify Hub <notify@example.com>",
                "tls_mode": "none",
            },
        )
        self.check("创建共享发信配置返回 201", status == 201, f"{status} {body}")
        email_sender_id = body.get("id") if isinstance(body, dict) else None

        status, _, _ = self.create_channel(
            f"bad-email-{self.suffix}",
            "email",
            {"sender_id": email_sender_id, "to": []},
        )
        self.check("邮件缺少收件人返回 400", status == 400, str(status))

        status, _, _ = self.create_channel(
            f"bad-email-sender-{self.suffix}",
            "email",
            {"sender_id": "missing-sender", "to": ["ops@example.com"]},
        )
        self.check("邮件引用不存在发信配置返回 400", status == 400, str(status))

        status, _, body = self.create_channel(
            f"webhook-ok-{self.suffix}",
            "webhook",
            {
                "url": f"http://{mock_host}:{self.mocks.http_port}/ok",
                "headers": {"X-Test": "yes"},
                "timeout_seconds": 5,
            },
        )
        self.check("创建成功 Webhook 渠道返回 201", status == 201, f"{status} {body}")
        self.check(
            "Webhook 响应隐藏自定义请求头",
            body.get("config", {}).get("headers", {}).get("X-Test") == "***",
            f"{body}",
        )
        webhook_ok_id = body.get("id") if isinstance(body, dict) else None

        status, _, body = self.create_channel(
            f"webhook-fail-{self.suffix}",
            "webhook",
            {
                "url": f"http://{mock_host}:{self.mocks.http_port}/fail",
                "timeout_seconds": 5,
            },
        )
        self.check("创建失败 Webhook 渠道返回 201", status == 201, f"{status} {body}")
        webhook_fail_id = body.get("id") if isinstance(body, dict) else None

        status, _, body = self.create_channel(
            f"email-{self.suffix}",
            "email",
            {"sender_id": email_sender_id, "to": ["ops@example.com"]},
        )
        self.check("创建邮件渠道返回 201", status == 201, f"{status} {body}")
        email_id = body.get("id") if isinstance(body, dict) else None
        self.check(
            "邮件渠道响应引用共享发信配置",
            isinstance(body, dict)
            and body.get("config", {}).get("sender_id") == email_sender_id
            and "password" not in body.get("config", {}),
            f"{body}",
        )

        status, _, _ = self.create_channel(
            f"bad-im-push-{self.suffix}",
            "im_push_bridge",
            {
                "url": f"http://{mock_host}:{self.mocks.im_push_port}/api/dsh-im-push/send",
                "secret": "too-short",
            },
        )
        self.check("IM 推送桥密钥过短返回 400", status == 400, str(status))

        status, _, body = self.create_channel(
            f"im-push-{self.suffix}",
            "im_push_bridge",
            {
                "url": f"http://{mock_host}:{self.mocks.im_push_port}/api/dsh-im-push/send",
                "secret": IM_PUSH_SECRET,
                "timeout_seconds": 5,
            },
        )
        self.check(
            "创建 IM 推送桥渠道返回 201 且隐藏密钥",
            status == 201
            and body.get("type") == "im_push_bridge"
            and body.get("config", {}).get("secret") == "***"
            and body.get("config", {}).get("url")
            == f"http://{mock_host}:{self.mocks.im_push_port}/api/dsh-im-push/send",
            f"{status} {body}",
        )
        im_push_id = body.get("id") if isinstance(body, dict) else None

        status, _, body = self.client.request(
            "PATCH",
            f"/api/v1/channels/{im_push_id}",
            {
                "config": {
                    "url": f"http://{mock_host}:{self.mocks.im_push_port}/api/dsh-im-push/send",
                    "timeout_seconds": 6,
                }
            },
        )
        self.check(
            "IM 推送桥更新省略 secret 保留旧密钥",
            status == 200
            and body.get("config", {}).get("secret") == "***"
            and body.get("config", {}).get("timeout_seconds") == 6,
            f"{status} {body}",
        )

        bark_device_key = f"e2e-bark-device-key-{self.suffix}"
        bark_group = f"e2e-bark-group-{self.suffix}"
        bark_group_updated = f"e2e-bark-group-updated-{self.suffix}"
        status, _, _ = self.create_channel(
            f"bad-bark-{self.suffix}",
            "bark",
            {"url": f"http://{mock_host}:{self.mocks.bark_port}", "device_key": ""},
        )
        self.check("Bark 缺少设备密钥返回 400", status == 400, str(status))

        status, _, body = self.create_channel(
            f"bark-{self.suffix}",
            "bark",
            {
                "url": f"http://{mock_host}:{self.mocks.bark_port}",
                "device_key": bark_device_key,
                "group": bark_group,
                "level": "timeSensitive",
                "timeout_seconds": 5,
            },
        )
        self.check(
            "创建 Bark 渠道返回 201 且隐藏设备密钥并保留 group/level",
            status == 201
            and body.get("type") == "bark"
            and body.get("config", {}).get("url") == f"http://{mock_host}:{self.mocks.bark_port}"
            and body.get("config", {}).get("group") == bark_group
            and body.get("config", {}).get("level") == "timeSensitive"
            and body.get("config", {}).get("device_key") == "***"
            and body.get("config", {}).get("timeout_seconds") == 5
            and bark_device_key not in json.dumps(body, ensure_ascii=False),
            f"{status} {body}",
        )
        bark_id = body.get("id") if isinstance(body, dict) else None

        status, _, body = self.client.request(
            "PATCH",
            f"/api/v1/channels/{bark_id}",
            {
                "config": {
                    "url": f"http://{mock_host}:{self.mocks.bark_port}",
                    "group": bark_group_updated,
                    "level": "passive",
                    "timeout_seconds": 6,
                }
            },
        )
        self.check(
            "Bark 更新省略 device_key 保留旧密钥并更新 group/level",
            status == 200
            and body.get("config", {}).get("device_key") == "***"
            and body.get("config", {}).get("group") == bark_group_updated
            and body.get("config", {}).get("level") == "passive"
            and body.get("config", {}).get("timeout_seconds") == 6
            and bark_device_key not in json.dumps(body, ensure_ascii=False),
            f"{status} {body}",
        )

        status, _, body = self.client.request(
            "DELETE", f"/api/v1/senders/{email_sender_id}"
        )
        self.check(
            "被渠道引用的发信配置禁止删除",
            status == 409 and body.get("error", {}).get("code") == "sender_in_use",
            f"{status} {body}",
        )

        status, _, body = self.client.request(
            "PATCH",
            f"/api/v1/channels/{webhook_ok_id}",
            {"name": f"webhook-renamed-{self.suffix}"},
        )
        self.check(
            "PATCH 渠道名称成功",
            status == 200 and body.get("name") == f"webhook-renamed-{self.suffix}",
            f"{status} {body}",
        )
        status, _, _ = self.client.request(
            "PATCH", f"/api/v1/channels/{webhook_ok_id}", {"type": "log"}
        )
        self.check("禁止修改渠道类型返回 400", status == 400, str(status))

        status, _, body = self.client.request("GET", f"/api/v1/channels/{log_id}")
        self.check(
            "按 ID 查询渠道成功",
            status == 200 and body.get("name") == f"log-{self.suffix}",
            f"{status} {body}",
        )
        status, _, body = self.client.request("GET", "/api/v1/channels")
        self.check(
            "渠道列表包含已创建渠道",
            status == 200 and len(body.get("items", [])) >= 5,
            f"{status} {body}",
        )

        # 3. Multi-channel delivery: log + webhook ok + webhook fail + email.
        status, headers, body = self.send(
            [log_id, webhook_ok_id, webhook_fail_id, email_id]
        )
        deliveries = body.get("deliveries", []) if isinstance(body, dict) else []
        by_name = {item.get("channel_name"): item for item in deliveries}
        self.check("多渠道发送返回 201", status == 201, f"{status} {body}")
        self.check(
            "通知整体状态为 partial",
            isinstance(body, dict) and body.get("status") == "partial",
            f"{body}",
        )
        self.check("生成 4 条投递记录", len(deliveries) == 4, f"{deliveries}")
        self.check(
            "日志渠道投递成功",
            by_name.get(f"log-{self.suffix}", {}).get("status") == "success",
            f"{by_name}",
        )
        self.check(
            "成功 Webhook 投递成功",
            by_name.get(f"webhook-renamed-{self.suffix}", {}).get("status") == "success",
            f"{by_name}",
        )
        self.check(
            "失败 Webhook 投递失败",
            by_name.get(f"webhook-fail-{self.suffix}", {}).get("status") == "failed",
            f"{by_name}",
        )
        self.check(
            "失败 Webhook 记录 503 错误",
            "503" in by_name.get(f"webhook-fail-{self.suffix}", {}).get("error", ""),
            f"{by_name}",
        )
        self.check(
            "邮件渠道投递成功",
            by_name.get(f"email-{self.suffix}", {}).get("status") == "success",
            f"{by_name}",
        )
        self.check(
            "Location 指向通知详情",
            headers.get("location", "").startswith("/api/v1/notifications/"),
            str(headers),
        )
        notification_id = body.get("id") if isinstance(body, dict) else None

        # 3.1 IM push bridge delivery: updated config preserved the old secret.
        bridge_title = f"IM 推送-{self.suffix}"
        bridge_content = "通过 IM 推送桥发送的测试内容"
        status, _, body = self.client.request(
            "POST",
            "/api/v1/notifications",
            {
                "title": bridge_title,
                "content": bridge_content,
                "severity": "info",
                "channels": [im_push_id],
            },
        )
        bridge_deliveries = (
            body.get("deliveries", []) if isinstance(body, dict) else []
        )
        self.check(
            "IM 推送桥通知投递成功",
            status == 201
            and body.get("status") == "success"
            and len(bridge_deliveries) == 1
            and bridge_deliveries[0].get("channel_type") == "im_push_bridge"
            and bridge_deliveries[0].get("status") == "success"
            and bridge_deliveries[0].get("channel_config", {}).get("secret") == "***",
            f"{status} {body}",
        )
        bridge_records = read_jsonl(self.mock_dir / "im_push.jsonl")
        self.check(
            "Mock IM 推送桥收到 1 次请求",
            len(bridge_records) == 1,
            f"{bridge_records}",
        )
        if bridge_records:
            record = bridge_records[0]
            self.check(
                "IM 推送桥请求方法、路径与密钥正确",
                record.get("method") == "POST"
                and record.get("path") == "/api/dsh-im-push/send"
                and record.get("headers", {}).get("x-push-secret") == IM_PUSH_SECRET,
                f"{record}",
            )
            try:
                bridge_payload = json.loads(record.get("body", "{}"))
            except json.JSONDecodeError:
                bridge_payload = None
            self.check(
                "IM 推送桥载荷仅包含标题与正文文本且末尾带发送时间",
                isinstance(bridge_payload, dict)
                and set(bridge_payload.keys()) == {"text"}
                and has_send_time_footer(
                    bridge_payload.get("text", ""),
                    f"{bridge_title}\n{bridge_content}",
                ),
                f"{bridge_payload}",
            )

        # 3.2 Bark delivery: PATCH preserved device_key; body has group/level fields.
        bark_title = f"Bark 推送-{self.suffix}"
        bark_content = "通过 Bark 发送的测试内容"
        status, _, body = self.client.request(
            "POST",
            "/api/v1/notifications",
            {
                "title": bark_title,
                "content": bark_content,
                "severity": "warning",
                "metadata": {"source": "e2e-bark"},
                "channels": [bark_id],
            },
        )
        bark_deliveries = body.get("deliveries", []) if isinstance(body, dict) else []
        self.check(
            "Bark 通知投递成功且快照隐藏设备密钥",
            status == 201
            and body.get("status") == "success"
            and len(bark_deliveries) == 1
            and bark_deliveries[0].get("channel_type") == "bark"
            and bark_deliveries[0].get("status") == "success"
            and bark_deliveries[0].get("channel_config", {}).get("device_key") == "***"
            and bark_deliveries[0].get("channel_config", {}).get("group") == bark_group_updated
            and bark_deliveries[0].get("channel_config", {}).get("level") == "passive"
            and bark_device_key not in json.dumps(body, ensure_ascii=False),
            f"{status} {body}",
        )
        bark_records = read_jsonl(self.mock_dir / "bark.jsonl")
        self.check(
            "Mock Bark 收到 1 次请求",
            len(bark_records) == 1,
            f"{bark_records}",
        )
        if bark_records:
            record = bark_records[0]
            try:
                bark_payload = json.loads(record.get("body", "{}"))
            except json.JSONDecodeError:
                bark_payload = None
            self.check(
                "Bark 请求方法、路径与请求头正确",
                record.get("method") == "POST"
                and record.get("path") == "/push"
                and record.get("headers", {}).get("content-type") == "application/json; charset=utf-8"
                and record.get("headers", {}).get("user-agent") == "notify-hub",
                f"{record}",
            )
            self.check(
                "Bark 请求体包含 device_key/title/body/group/level 且保留旧密钥",
                isinstance(bark_payload, dict)
                and set(bark_payload.keys())
                == {"device_key", "title", "body", "group", "level"}
                and bark_payload.get("device_key") == bark_device_key
                and bark_payload.get("title") == bark_title
                and has_send_time_footer(bark_payload.get("body", ""), bark_content)
                and bark_payload.get("group") == bark_group_updated
                and bark_payload.get("level") == "passive",
                f"{bark_payload}",
            )

        # 3.5 Send-only key permissions and idempotency payload binding.
        status, _, body = self.create_send_key(
            app_id, route_main_id, f"send-only-{self.suffix}"
        )
        send_only_key = body.get("api_key") if isinstance(body, dict) else None
        self.check(
            "创建发送密钥用于权限测试返回 201",
            status == 201
            and isinstance(send_only_key, str)
            and send_only_key.startswith("nh_send_")
            and body.get("application_id") == app_id
            and body.get("application_name") == app_name
            and body.get("route_id") == route_main_id
            and body.get("route_name") == f"main-{self.suffix}"
            and "key_hash" not in json.dumps(body)
            and "allowed_channels" not in body,
            f"{status} keys={sorted(body.keys()) if isinstance(body, dict) else type(body).__name__}",
        )
        send_only_client = APIClient(self.client.base_url, send_only_key)
        for path in ("/api/v1/channels", "/api/v1/notifications", "/api/v1/routes", "/api/v1/send-keys"):
            status, _, body = send_only_client.request("GET", path)
            self.check(f"发送密钥访问 {path} 返回 403", status == 403, f"{status} {body}")

        status, _, body = send_only_client.request("GET", "/api/v1/send/context")
        supported_channels = body.get("channels", []) if isinstance(body, dict) else []
        self.check(
            "发送密钥查询上下文包含应用、路由与启用渠道及 min_severity",
            status == 200
            and body.get("key_id") is not None
            and body.get("key_name") == f"send-only-{self.suffix}"
            and body.get("application_id") == app_id
            and body.get("application_name") == app_name
            and body.get("route_id") == route_main_id
            and body.get("route_name") == f"main-{self.suffix}"
            and body.get("route_enabled") is True
            and len(supported_channels) == 1
            and supported_channels[0].get("name") == f"log-{self.suffix}"
            and supported_channels[0].get("min_severity") == "info"
            and "config" not in supported_channels[0],
            f"{status} {body}",
        )
        status, _, body = self.client.request("GET", "/api/v1/send/context")
        self.check(
            "管理员密钥访问发送密钥上下文返回 403",
            status == 403 and body.get("error", {}).get("code") == "forbidden",
            f"{status} {body}",
        )
        status, _, body = send_only_client.request("GET", "/api/v1/send/channels")
        self.check(
            "旧 send/channels 接口已移除返回 404",
            status == 404 and body.get("error", {}).get("code") == "not_found",
            f"{status} {body}",
        )

        for label, channels_value in (
            ("空数组", []),
            ("null", None),
            ("非数组", "log"),
        ):
            status, _, body = send_only_client.request(
                "POST",
                "/api/v1/notifications",
                {
                    "title": f"发送密钥-channels-{self.suffix}",
                    "content": "send key must not pass channels",
                    "severity": "info",
                    "channels": channels_value,
                },
            )
            self.check(
                f"发送密钥请求包含 channels（{label}）返回 400",
                status == 400 and body.get("error", {}).get("code") == "invalid_request",
                f"{status} {body}",
            )
        status, _, body = self.send_via_key(
            send_only_client,
            f"发送密钥-{self.suffix}",
            "send-only key can send",
            severity="warning",
        )
        self.check(
            "发送密钥无需 channels 即可发送通知",
            status == 201
            and body.get("status") == "success"
            and body.get("application_id") == app_id
            and body.get("route_id") == route_main_id
            and body.get("route_name") == f"main-{self.suffix}",
            f"{status} {body}",
        )
        send_only_id = body.get("id") if isinstance(body, dict) else None
        send_only_deliveries = body.get("deliveries", []) if isinstance(body, dict) else []
        self.check(
            "发送密钥发送响应不包含渠道配置快照",
            bool(send_only_deliveries)
            and all("channel_config" not in item for item in send_only_deliveries)
            and len(send_only_deliveries) == 1
            and send_only_deliveries[0].get("channel_name") == f"log-{self.suffix}",
            f"{send_only_deliveries}",
        )
        status, _, body = send_only_client.request(
            "GET", f"/api/v1/notifications/{send_only_id}"
        )
        self.check(
            "发送密钥访问通知详情返回 403",
            status == 403,
            f"{status} {body}",
        )
        status, _, body = self.client.request(
            "GET", f"/api/v1/notifications/{send_only_id}"
        )
        self.check(
            "管理员仍可读取渠道配置快照",
            status == 200
            and any("channel_config" in item for item in body.get("deliveries", [])),
            f"{status} {body}",
        )

        idempotency_payload = {
            "title": f"幂等-{self.suffix}",
            "content": "only once",
            "severity": "info",
            "channels": [log_id],
        }
        idempotency_headers = {"Idempotency-Key": f"e2e-{self.suffix}"}
        status, _, body = self.client.request(
            "POST",
            "/api/v1/notifications",
            idempotency_payload,
            extra_headers=idempotency_headers,
        )
        self.check("幂等键首次发送返回 201", status == 201, f"{status} {body}")
        idempotent_id = body.get("id") if isinstance(body, dict) else None
        status, _, body = self.client.request(
            "POST",
            "/api/v1/notifications",
            idempotency_payload,
            extra_headers=idempotency_headers,
        )
        self.check(
            "相同幂等键与内容返回首次通知",
            status == 201 and body.get("id") == idempotent_id,
            f"{status} {body}",
        )
        changed_payload = dict(idempotency_payload)
        changed_payload["content"] = "different payload"
        status, _, body = self.client.request(
            "POST",
            "/api/v1/notifications",
            changed_payload,
            extra_headers=idempotency_headers,
        )
        self.check(
            "相同幂等键不同内容返回 409",
            status == 409
            and body.get("error", {}).get("code") == "idempotency_conflict",
            f"{status} {body}",
        )

        # 3.6 Managed send keys: create, restrict, list and revoke.
        status, _, body = self.create_send_key(
            app_id, route_main_id, f"managed-{self.suffix}"
        )
        managed_key = body.get("api_key") if isinstance(body, dict) else None
        managed_id = body.get("id") if isinstance(body, dict) else None
        self.check(
            "创建托管发送密钥返回 201 和一次性明文",
            status == 201
            and isinstance(managed_key, str)
            and managed_key.startswith("nh_send_")
            and "key_hash" not in json.dumps(body),
            f"{status} keys={sorted(body.keys()) if isinstance(body, dict) else type(body).__name__}",
        )
        status, _, body = self.client.request("GET", "/api/v1/send-keys")
        key_items = body.get("items", []) if isinstance(body, dict) else []
        self.check(
            "发送密钥列表不返回完整密钥",
            status == 200
            and any(item.get("id") == managed_id for item in key_items)
            and managed_key not in json.dumps(body)
            and all("api_key" not in item for item in key_items),
            f"{status} {body}",
        )
        managed_client = APIClient(self.client.base_url, managed_key)
        status, _, body = managed_client.request("GET", "/api/v1/send/context")
        supported_managed = body.get("channels", []) if isinstance(body, dict) else []
        self.check(
            "托管发送密钥只能查询绑定路由渠道",
            status == 200
            and body.get("key_id") == managed_id
            and body.get("key_name") == f"managed-{self.suffix}"
            and body.get("application_id") == app_id
            and body.get("route_id") == route_main_id
            and body.get("route_enabled") is True
            and len(supported_managed) == 1
            and supported_managed[0].get("name") == f"log-{self.suffix}"
            and supported_managed[0].get("min_severity") == "info",
            f"{status} {body}",
        )
        status, _, _ = managed_client.request("GET", "/api/v1/channels")
        self.check("托管发送密钥访问渠道管理返回 403", status == 403, str(status))
        status, _, body = managed_client.request(
            "POST",
            "/api/v1/notifications",
            {
                "title": f"托管密钥-{self.suffix}",
                "content": "must reject channels",
                "severity": "warning",
                "channels": [webhook_ok_id],
            },
        )
        self.check(
            "托管发送密钥传入 channels 返回 400",
            status == 400 and body.get("error", {}).get("code") == "invalid_request",
            f"{status} {body}",
        )
        status, _, body = self.send_via_key(
            managed_client,
            f"托管密钥-{self.suffix}",
            "allowed log channel",
            severity="warning",
        )
        managed_notification_id = body.get("id") if isinstance(body, dict) else None
        self.check(
            "托管发送密钥按绑定路由发送成功",
            status == 201
            and body.get("application_id") == app_id
            and body.get("application_name") == app_name
            and body.get("route_id") == route_main_id
            and body.get("route_name") == f"main-{self.suffix}",
            f"{status} {body}",
        )
        status, _, _ = managed_client.request(
            "DELETE", f"/api/v1/send-keys/{managed_id}"
        )
        self.check("托管发送密钥不能删除密钥返回 403", status == 403, str(status))
        status, _, body = self.client.request(
            "DELETE", f"/api/v1/send-keys/{managed_id}"
        )
        self.check("管理员删除托管发送密钥返回 204", status == 204, str(status))
        status, _, _ = managed_client.request("GET", "/api/v1/send/context")
        self.check("删除后托管发送密钥立即失效返回 401", status == 401, str(status))

        # Rotate the send key under the same application and verify history linkage.
        status, _, body = self.create_send_key(
            app_id, route_main_id, f"managed-rotated-{self.suffix}"
        )
        rotated_key = body.get("api_key") if isinstance(body, dict) else None
        self.check(
            "同应用创建轮换发送密钥返回 201 且保持路由",
            status == 201
            and isinstance(rotated_key, str)
            and body.get("application_id") == app_id
            and body.get("application_name") == app_name
            and body.get("route_id") == route_main_id,
            f"{status} {body}",
        )
        rotated_client = APIClient(self.client.base_url, rotated_key)
        status, _, body = self.send_via_key(
            rotated_client,
            f"轮换密钥-{self.suffix}",
            "rotated key sends under the same application",
            severity="warning",
        )
        rotated_notification_id = body.get("id") if isinstance(body, dict) else None
        self.check(
            "轮换发送密钥发送通知成功",
            status == 201
            and body.get("application_id") == app_id
            and body.get("application_name") == app_name
            and body.get("route_id") == route_main_id
            and body.get("route_name") == f"main-{self.suffix}",
            f"{status} {body}",
        )
        status, _, body = self.client.request(
            "GET", f"/api/v1/notifications?application_id={app_id}"
        )
        app_notifications = body.get("items", []) if isinstance(body, dict) else []
        app_notification_ids = {item.get("id") for item in app_notifications}
        self.check(
            "按应用筛选可关联轮换前后通知",
            status == 200
            and len(app_notifications) >= 3
            and {send_only_id, managed_notification_id, rotated_notification_id}
            <= app_notification_ids
            and notification_id not in app_notification_ids
            and all(
                item.get("application_id") == app_id
                and item.get("application_name") == app_name
                for item in app_notifications
            ),
            f"{status} {body}",
        )

        # 3.7 API key expiration validation and response normalization.
        for label, payload in (
            (
                "非法过期时间格式",
                {"application_id": app_id, "route_id": route_main_id, "name": f"expiry-bad-{self.suffix}", "expires_at": "not-a-time"},
            ),
            (
                "过去过期时间",
                {"application_id": app_id, "route_id": route_main_id, "name": f"expiry-past-{self.suffix}", "expires_at": "2020-01-01T00:00:00Z"},
            ),
        ):
            status, _, body = self.client.request("POST", "/api/v1/send-keys", payload)
            self.check(
                f"发送密钥{label}返回 400",
                status == 400,
                f"{status} {body}",
            )
        status, _, body = self.create_send_key(
            app_id,
            route_main_id,
            f"expiry-future-{self.suffix}",
            expires_at="2099-01-01T08:00:00+08:00",
        )
        expiry_key_id = body.get("id") if isinstance(body, dict) else None
        expiry_key = body.get("api_key") if isinstance(body, dict) else None
        self.check(
            "发送密钥过期时间归一化为 UTC 返回 201",
            status == 201
            and isinstance(expiry_key, str)
            and body.get("expires_at") == "2099-01-01T00:00:00Z",
            f"{status} {body}",
        )
        expiry_client = APIClient(self.client.base_url, expiry_key)
        status, _, body = expiry_client.request("GET", "/api/v1/send/context")
        self.check("未过期发送密钥可访问发送上下文", status == 200, f"{status} {body}")
        status, _, body = self.client.request("GET", "/api/v1/send-keys")
        expiry_items = body.get("items", []) if isinstance(body, dict) else []
        self.check(
            "发送密钥列表包含归一化过期时间",
            status == 200
            and any(
                item.get("id") == expiry_key_id
                and item.get("expires_at") == "2099-01-01T00:00:00Z"
                for item in expiry_items
            ),
            f"{status} {body}",
        )
        status, _, _ = self.client.request(
            "DELETE", f"/api/v1/send-keys/{expiry_key_id}"
        )
        self.check("删除带过期时间发送密钥返回 204", status == 204, str(status))

        # 4. Verify the webhook actually received the expected requests.
        webhook_records = [
            record
            for record in read_jsonl(self.mock_dir / "webhook.jsonl")
            if record.get("path") in ("/ok", "/fail")
        ]
        self.check("Mock Webhook 收到 2 次请求", len(webhook_records) == 2, f"{webhook_records}")
        self.check(
            "Webhook 请求路径包含 /ok 和 /fail",
            sorted(record.get("path") for record in webhook_records) == ["/fail", "/ok"],
            f"{webhook_records}",
        )
        ok_records = [record for record in webhook_records if record.get("path") == "/ok"]
        if ok_records:
            record = ok_records[0]
            payload = json.loads(record.get("body", "{}"))
            self.check("Webhook 使用 POST", record.get("method") == "POST", f"{record}")
            self.check(
                "Webhook 自定义请求头生效",
                record.get("headers", {}).get("X-Test") == "yes",
                f"{record.get('headers')}",
            )
            self.check(
                "Webhook User-Agent 为 notify-hub",
                record.get("headers", {}).get("User-Agent") == "notify-hub",
                f"{record.get('headers')}",
            )
            self.check(
                "Webhook 载荷包含通知 ID",
                payload.get("notification_id") == notification_id,
                f"{payload}",
            )
            self.check("Webhook 载荷包含标题", payload.get("title") == self.title, f"{payload}")
            self.check(
                "Webhook 载荷 severity 为 warning",
                payload.get("severity") == "warning",
                f"{payload}",
            )
            self.check(
                "Webhook 正文末尾带发送时间",
                has_send_time_footer(payload.get("content", ""), "这是一条端到端功能测试通知。"),
                f"{payload}",
            )
            self.check(
                "Webhook 载荷 metadata 正确",
                payload.get("metadata", {}).get("suffix") == self.suffix,
                f"{payload}",
            )

        # 5. Verify the email actually reached the mock SMTP server.
        email_records = read_jsonl(self.mock_dir / "email.jsonl")
        self.check("Mock SMTP 收到 1 封邮件", len(email_records) == 1, f"count={len(email_records)}")
        if email_records:
            record = email_records[0]
            message = email.message_from_string(record.get("data", ""))
            subject = str(
                email.header.make_header(
                    email.header.decode_header(message.get("Subject", ""))
                )
            )
            body_text = message.get_payload(decode=True).decode("utf-8", errors="replace")
            self.check("邮件信封发件人正确", record.get("from") == "notify@example.com", f"{record}")
            self.check("邮件信封收件人正确", record.get("to") == ["ops@example.com"], f"{record}")
            self.check("邮件主题正确", subject == self.title, f"{subject}")
            self.check("邮件收件人正确", "ops@example.com" in message.get("To", ""), message.get("To", ""))
            self.check(
                "邮件正文包含通知内容",
                "这是一条端到端功能测试通知。" in body_text,
                body_text[:200],
            )
            self.check("邮件正文包含通知 ID", notification_id in body_text, body_text[:300])
            self.check(
                "邮件正文末尾包含发送时间",
                bool(SEND_TIME_SUFFIX_RE.search(body_text.rstrip())),
                body_text[:400],
            )

        # 5.1 Task routes, route-bound send keys, skipped deliveries and
        # route-scoped idempotency.
        for label, payload in (
            (
                "缺少 application_id",
                {"name": f"bad-{self.suffix}", "channels": [{"channel_id": log_id}]},
            ),
            (
                "不存在的 application_id",
                {
                    "application_id": "missing-app",
                    "name": f"bad-{self.suffix}",
                    "channels": [{"channel_id": log_id}],
                },
            ),
            (
                "空白路由名称",
                {
                    "application_id": app_id,
                    "name": "   ",
                    "channels": [{"channel_id": log_id}],
                },
            ),
            (
                "缺少 channels",
                {"application_id": app_id, "name": f"bad-{self.suffix}"},
            ),
            (
                "空 channels",
                {
                    "application_id": app_id,
                    "name": f"bad-{self.suffix}",
                    "channels": [],
                },
            ),
            (
                "重复 channel_id",
                {
                    "application_id": app_id,
                    "name": f"bad-{self.suffix}",
                    "channels": [{"channel_id": log_id}, {"channel_id": log_id}],
                },
            ),
            (
                "非法 min_severity",
                {
                    "application_id": app_id,
                    "name": f"bad-{self.suffix}",
                    "channels": [{"channel_id": log_id, "min_severity": "loud"}],
                },
            ),
            (
                "不存在的渠道",
                {
                    "application_id": app_id,
                    "name": f"bad-{self.suffix}",
                    "channels": [{"channel_id": "missing-channel"}],
                },
            ),
            (
                "未知路由字段",
                {
                    "application_id": app_id,
                    "name": f"bad-{self.suffix}",
                    "channels": [{"channel_id": log_id}],
                    "extra": True,
                },
            ),
            (
                "channels 内未知字段",
                {
                    "application_id": app_id,
                    "name": f"bad-{self.suffix}",
                    "channels": [{"channel_id": log_id, "extra": True}],
                },
            ),
        ):
            status, _, body = self.client.request("POST", "/api/v1/routes", payload)
            self.check(
                f"路由校验：{label}返回 400",
                status == 400 and body.get("error", {}).get("code") == "invalid_request",
                f"{status} {body}",
            )
        status, _, body = self.client.request(
            "POST",
            "/api/v1/routes",
            {
                "application_id": app_id,
                "name": f"main-{self.suffix}",
                "channels": [{"channel_id": log_id}],
            },
        )
        self.check(
            "同应用路由重名返回 409",
            status == 409 and body.get("error", {}).get("code") == "conflict",
            f"{status} {body}",
        )
        status, _, body = self.client.request("GET", "/api/v1/routes/missing")
        self.check(
            "查询不存在路由返回 404 route_not_found",
            status == 404 and body.get("error", {}).get("code") == "route_not_found",
            f"{status} {body}",
        )
        status, _, body = self.client.request(
            "GET", f"/api/v1/routes?application_id={app_id}"
        )
        listed_routes = body.get("items", []) if isinstance(body, dict) else []
        self.check(
            "路由列表支持 application_id 过滤",
            status == 200
            and any(item.get("id") == route_main_id for item in listed_routes)
            and all(item.get("application_id") == app_id for item in listed_routes),
            f"{status} {body}",
        )
        for label, method, path, payload, expected_status, expected_code in (
            ("空 PATCH", "PATCH", f"/api/v1/routes/{route_main_id}", {}, 400, "invalid_request"),
            (
                "channels 为空数组",
                "PATCH",
                f"/api/v1/routes/{route_main_id}",
                {"channels": []},
                400,
                "invalid_request",
            ),
            (
                "channels 为 null",
                "PATCH",
                f"/api/v1/routes/{route_main_id}",
                {"channels": None},
                400,
                "invalid_request",
            ),
            (
                "替换 channels 缺少 min_severity",
                "PATCH",
                f"/api/v1/routes/{route_main_id}",
                {"channels": [{"channel_id": log_id}]},
                400,
                "invalid_request",
            ),
            (
                "未知 PATCH 字段",
                "PATCH",
                f"/api/v1/routes/{route_main_id}",
                {"name": "x", "unknown": 1},
                400,
                "invalid_request",
            ),
            ("删除路由", "DELETE", f"/api/v1/routes/{route_main_id}", None, 405, "method_not_allowed"),
        ):
            status, _, body = self.client.request(method, path, payload)
            self.check(
                f"路由操作：{label}返回 {expected_status} {expected_code}",
                status == expected_status
                and body.get("error", {}).get("code") == expected_code,
                f"{status} {body}",
            )

        # Mixed outcome: log(info) delivers, webhook_fail(critical) is skipped.
        mixed_name = f"mixed-{self.suffix}"
        status, _, body = self.create_route(
            app_id,
            mixed_name,
            [
                {"channel_id": log_id, "min_severity": "info"},
                {"channel_id": webhook_fail_id, "min_severity": "critical"},
            ],
        )
        route_mixed_id = body.get("id") if isinstance(body, dict) else None
        mixed_channels = {
            item.get("channel_id"): item for item in body.get("channels", [])
        } if isinstance(body, dict) else {}
        self.check(
            "创建混合级别路由返回 201 且渠道元数据完整",
            status == 201
            and isinstance(route_mixed_id, str)
            and mixed_channels.get(log_id, {}).get("min_severity") == "info"
            and mixed_channels.get(webhook_fail_id, {}).get("min_severity") == "critical"
            and "config" not in json.dumps(body),
            f"{status} {body}",
        )
        status, _, body = self.create_send_key(
            app_id, route_mixed_id, f"mixed-key-{self.suffix}"
        )
        mixed_key_secret = body.get("api_key") if isinstance(body, dict) else None
        mixed_key_id = body.get("id") if isinstance(body, dict) else None
        self.check("创建混合路由发送密钥返回 201", status == 201, f"{status} {body}")
        mixed_client = APIClient(self.client.base_url, mixed_key_secret)
        status, _, body = mixed_client.request("GET", "/api/v1/send/context")
        mixed_supported = body.get("channels", []) if isinstance(body, dict) else []
        mixed_supported_map = {item.get("id"): item for item in mixed_supported}
        self.check(
            "混合路由发送密钥查询渠道包含 min_severity",
            status == 200
            and body.get("route_id") == route_mixed_id
            and body.get("route_enabled") is True
            and len(mixed_supported) == 2
            and mixed_supported_map.get(log_id, {}).get("min_severity") == "info"
            and mixed_supported_map.get(webhook_fail_id, {}).get("min_severity") == "critical"
            and all("config" not in item for item in mixed_supported),
            f"{status} {body}",
        )
        status, _, body = self.send_via_key(
            mixed_client,
            f"mixed-route-{self.suffix}",
            "log succeeds while critical webhook is skipped",
            severity="warning",
        )
        mixed_notification_id = body.get("id") if isinstance(body, dict) else None
        mixed_deliveries = body.get("deliveries", []) if isinstance(body, dict) else []
        mixed_by_id = {item.get("channel_id"): item for item in mixed_deliveries}
        mixed_skipped = mixed_by_id.get(webhook_fail_id, {})
        mixed_delivered = mixed_by_id.get(log_id, {})
        self.check(
            "混合路由按级别实际投递并跳过低级别渠道",
            status == 201
            and body.get("status") == "success"
            and body.get("route_id") == route_mixed_id
            and mixed_delivered.get("status") == "success"
            and len(mixed_delivered.get("attempts", [])) == 1
            and mixed_skipped.get("status") == "skipped"
            and mixed_skipped.get("skip_reason") == "severity_below_minimum"
            and not mixed_skipped.get("attempts")
            and not mixed_skipped.get("error")
            and mixed_skipped.get("finished_at") == body.get("created_at")
            and all("channel_config" not in item for item in mixed_deliveries),
            f"{status} {body}",
        )
        status, _, body = self.client.request(
            "PATCH",
            f"/api/v1/routes/{route_mixed_id}",
            {
                "name": f"mixed-renamed-{self.suffix}",
                "channels": [{"channel_id": log_id, "min_severity": "warning"}],
            },
        )
        self.check(
            "PATCH 路由更新名称并整体替换渠道绑定",
            status == 200
            and body.get("name") == f"mixed-renamed-{self.suffix}"
            and len(body.get("channels", [])) == 1
            and body.get("channels", [{}])[0].get("channel_id") == log_id
            and body.get("channels", [{}])[0].get("min_severity") == "warning",
            f"{status} {body}",
        )
        status, _, body = self.client.request(
            "GET", f"/api/v1/notifications/{mixed_notification_id}"
        )
        self.check(
            "历史通知路由名称随路由重命名更新",
            status == 200
            and body.get("route_id") == route_mixed_id
            and body.get("route_name") == f"mixed-renamed-{self.suffix}",
            f"{status} {body}",
        )
        status, _, body = self.client.request(
            "PATCH",
            f"/api/v1/send-keys/{mixed_key_id}",
            {"name": f"cannot-rename-{self.suffix}"},
        )
        self.check(
            "PATCH 发送密钥仅允许 route_id，其他字段返回 400",
            status == 400 and body.get("error", {}).get("code") == "invalid_request",
            f"{status} {body}",
        )
        status, _, body = self.client.request(
            "PATCH", f"/api/v1/send-keys/{mixed_key_id}", {}
        )
        self.check(
            "PATCH 发送密钥空请求返回 400",
            status == 400 and body.get("error", {}).get("code") == "invalid_request",
            f"{status} {body}",
        )
        status, _, body = self.client.request(
            "PATCH",
            f"/api/v1/send-keys/{mixed_key_id}",
            {"route_id": "missing-route"},
        )
        self.check(
            "PATCH 发送密钥绑定不存在路由返回 400",
            status == 400 and body.get("error", {}).get("code") == "invalid_request",
            f"{status} {body}",
        )

        # All-skipped route: no real deliveries, no attempts, no external calls.
        before_skipped_webhook = len(read_jsonl(self.mock_dir / "webhook.jsonl"))
        status, _, body = self.create_route(
            app_id,
            f"all-skipped-{self.suffix}",
            [
                {"channel_id": log_id, "min_severity": "critical"},
                {"channel_id": webhook_fail_id, "min_severity": "critical"},
            ],
        )
        route_all_skipped_id = body.get("id") if isinstance(body, dict) else None
        self.check("创建全跳过路由返回 201", status == 201 and isinstance(route_all_skipped_id, str), f"{status} {body}")
        status, _, body = self.create_send_key(
            app_id, route_all_skipped_id, f"all-skipped-key-{self.suffix}"
        )
        all_skipped_key_secret = body.get("api_key") if isinstance(body, dict) else None
        self.check("创建全跳过路由发送密钥返回 201", status == 201, f"{status} {body}")
        all_skipped_client = APIClient(self.client.base_url, all_skipped_key_secret)
        status, _, body = self.send_via_key(
            all_skipped_client,
            f"all-skipped-{self.suffix}",
            "all channels are below minimum severity",
            severity="warning",
        )
        all_skipped_notification_id = body.get("id") if isinstance(body, dict) else None
        all_skipped_deliveries = body.get("deliveries", []) if isinstance(body, dict) else []
        self.check(
            "全部跳过返回 201 且通知状态为 skipped",
            status == 201
            and body.get("status") == "skipped"
            and body.get("route_id") == route_all_skipped_id
            and body.get("finished_at") == body.get("created_at")
            and len(all_skipped_deliveries) == 2
            and all(
                item.get("status") == "skipped"
                and item.get("skip_reason") == "severity_below_minimum"
                and not item.get("attempts")
                and not item.get("error")
                and item.get("finished_at") == body.get("created_at")
                and "channel_config" not in item
                for item in all_skipped_deliveries
            ),
            f"{status} {body}",
        )
        status, _, body = self.client.request(
            "POST", f"/api/v1/notifications/{all_skipped_notification_id}/retry"
        )
        self.check(
            "全部跳过通知无失败投递不可重试",
            status == 409 and body.get("error", {}).get("code") == "no_failed_deliveries",
            f"{status} {body}",
        )
        self.check(
            "跳过投递不发起 Webhook 外呼",
            len(read_jsonl(self.mock_dir / "webhook.jsonl")) == before_skipped_webhook,
            f"before={before_skipped_webhook}",
        )

        # Disabled channel is skipped with channel_disabled.
        status, _, body = self.create_channel(
            f"disabled-route-{self.suffix}", "log", {"level": "info"}
        )
        disabled_channel_id = body.get("id") if isinstance(body, dict) else None
        status, _, _ = self.client.request(
            "PATCH", f"/api/v1/channels/{disabled_channel_id}", {"enabled": False}
        )
        self.check("禁用路由测试渠道返回 200", status == 200, str(status))
        status, _, body = self.create_route(
            app_id,
            f"disabled-channel-route-{self.suffix}",
            [{"channel_id": disabled_channel_id, "min_severity": "info"}],
        )
        route_disabled_channel_id = body.get("id") if isinstance(body, dict) else None
        self.check(
            "路由允许绑定已禁用渠道返回 201",
            status == 201
            and body.get("channels", [{}])[0].get("channel_enabled") is False,
            f"{status} {body}",
        )
        status, _, body = self.create_send_key(
            app_id, route_disabled_channel_id, f"disabled-channel-key-{self.suffix}"
        )
        disabled_channel_key_secret = body.get("api_key") if isinstance(body, dict) else None
        disabled_channel_client = APIClient(self.client.base_url, disabled_channel_key_secret)
        status, _, body = self.send_via_key(
            disabled_channel_client,
            f"disabled-channel-{self.suffix}",
            "disabled channel must be skipped",
            severity="info",
        )
        self.check(
            "禁用渠道投递记录 skipped 与 channel_disabled",
            status == 201
            and body.get("status") == "skipped"
            and len(body.get("deliveries", [])) == 1
            and body.get("deliveries", [{}])[0].get("status") == "skipped"
            and body.get("deliveries", [{}])[0].get("skip_reason") == "channel_disabled",
            f"{status} {body}",
        )

        # Disabled route denies new sends but still allows idempotent replay.
        status, _, body = self.create_route(
            app_id,
            f"disabled-route-{self.suffix}",
            [{"channel_id": log_id, "min_severity": "info"}],
        )
        route_disabled_id = body.get("id") if isinstance(body, dict) else None
        self.check("创建禁用流程路由返回 201", status == 201 and isinstance(route_disabled_id, str), f"{status} {body}")
        status, _, body = self.create_send_key(
            app_id, route_disabled_id, f"disabled-route-key-1-{self.suffix}"
        )
        disabled_route_key1 = APIClient(self.client.base_url, body.get("api_key"))
        status, _, body = self.create_send_key(
            app_id, route_disabled_id, f"disabled-route-key-2-{self.suffix}"
        )
        disabled_route_key2_secret = body.get("api_key") if isinstance(body, dict) else None
        disabled_route_key2 = APIClient(self.client.base_url, disabled_route_key2_secret)
        self.check("为禁用流程路由创建两个密钥返回 201", status == 201, f"{status} {body}")
        status, _, body = self.send_via_key(
            disabled_route_key1,
            f"disabled-route-{self.suffix}",
            "same payload",
            severity="info",
            idempotency_key=f"disabled-route-idem-{self.suffix}",
        )
        disabled_route_notification_id = body.get("id") if isinstance(body, dict) else None
        self.check("禁用路由前首次发送返回 201", status == 201 and isinstance(disabled_route_notification_id, str), f"{status} {body}")
        status, _, body = self.client.request(
            "PATCH", f"/api/v1/routes/{route_disabled_id}", {"enabled": False}
        )
        self.check(
            "禁用路由返回 200",
            status == 200 and body.get("enabled") is False,
            f"{status} {body}",
        )
        status, _, body = self.create_send_key(
            app_id, route_disabled_id, f"disabled-route-key-3-{self.suffix}"
        )
        disabled_route_key3_secret = body.get("api_key") if isinstance(body, dict) else None
        self.check(
            "禁用路由仍允许创建发送密钥",
            status == 201 and body.get("route_id") == route_disabled_id,
            f"{status} {body}",
        )
        disabled_route_key3 = APIClient(self.client.base_url, disabled_route_key3_secret)
        status, _, body = self.send_via_key(
            disabled_route_key3, f"new-disabled-{self.suffix}", "must be denied", severity="info"
        )
        self.check(
            "禁用路由的新发送返回 403 route_disabled",
            status == 403 and body.get("error", {}).get("code") == "route_disabled",
            f"{status} {body}",
        )
        status, _, body = disabled_route_key2.request("GET", "/api/v1/send/context")
        self.check(
            "禁用路由查询上下文返回 200 且 route_enabled=false、channels 为空",
            status == 200
            and body.get("route_id") == route_disabled_id
            and body.get("route_name") == f"disabled-route-{self.suffix}"
            and body.get("route_enabled") is False
            and body.get("channels") == [],
            f"{status} {body}",
        )
        status, _, body = self.send_via_key(
            disabled_route_key2,
            f"disabled-route-{self.suffix}",
            "same payload",
            severity="info",
            idempotency_key=f"disabled-route-idem-{self.suffix}",
        )
        self.check(
            "禁用路由后已有幂等键仍可重放",
            status == 201 and body.get("id") == disabled_route_notification_id,
            f"{status} {body}",
        )
        status, _, body = self.send_via_key(
            disabled_route_key2,
            f"disabled-route-{self.suffix}",
            "changed payload",
            severity="info",
            idempotency_key=f"disabled-route-idem-{self.suffix}",
        )
        self.check(
            "禁用路由后同幂等键不同内容仍返回 409",
            status == 409 and body.get("error", {}).get("code") == "idempotency_conflict",
            f"{status} {body}",
        )
        status, _, body = self.client.request(
            "PATCH", f"/api/v1/routes/{route_disabled_id}", {"enabled": True}
        )
        self.check("重新启用路由返回 200", status == 200 and body.get("enabled") is True, f"{status} {body}")
        status, _, body = disabled_route_key2.request("GET", "/api/v1/send/context")
        self.check(
            "重新启用后禁用流程密钥上下文恢复 route_enabled=true",
            status == 200 and body.get("route_enabled") is True and len(body.get("channels", [])) == 1,
            f"{status} {body}",
        )

        # Key route rebinding uses PATCH /send-keys/{id} only.
        status, _, body = self.create_send_key(
            app_id, route_main_id, f"rebind-key-{self.suffix}"
        )
        rebind_key_id = body.get("id") if isinstance(body, dict) else None
        rebind_key_secret = body.get("api_key") if isinstance(body, dict) else None
        self.check("创建待调整路由密钥返回 201", status == 201 and isinstance(rebind_key_id, str), f"{status} {body}")
        status, _, body = self.client.request(
            "POST",
            "/api/v1/send-keys",
            {"application_id": app_id, "name": f"missing-route-{self.suffix}"},
        )
        self.check(
            "创建发送密钥缺少 route_id 返回 400",
            status == 400 and body.get("error", {}).get("code") == "invalid_request",
            f"{status} {body}",
        )
        status, _, body = self.client.request(
            "POST",
            "/api/v1/send-keys",
            {
                "application_id": app_id,
                "route_id": route_main_id,
                "name": f"old-field-{self.suffix}",
                "allowed_channels": [log_id],
            },
        )
        self.check(
            "创建发送密钥携带旧 allowed_channels 字段返回 400",
            status == 400 and body.get("error", {}).get("code") == "invalid_request",
            f"{status} {body}",
        )
        status, _, body = self.client.request(
            "PATCH",
            f"/api/v1/send-keys/{rebind_key_id}",
            {"route_id": route_all_skipped_id},
        )
        self.check(
            "PATCH 发送密钥调整路由返回 200",
            status == 200
            and body.get("route_id") == route_all_skipped_id
            and body.get("route_name") == f"all-skipped-{self.suffix}",
            f"{status} {body}",
        )
        rebind_client = APIClient(self.client.base_url, rebind_key_secret)
        status, _, body = self.send_via_key(
            rebind_client,
            f"rebound-key-{self.suffix}",
            "rebound route skips warning below critical",
            severity="warning",
        )
        self.check(
            "调整路由后的密钥按新路由过滤",
            status == 201 and body.get("status") == "skipped" and body.get("route_id") == route_all_skipped_id,
            f"{status} {body}",
        )

        # Send-key required severity and admin manual severity requirement.
        status, _, body = mixed_client.request(
            "POST",
            "/api/v1/notifications",
            {"title": "missing severity", "content": "must fail"},
        )
        self.check(
            "发送密钥缺少 severity 返回 400",
            status == 400 and body.get("error", {}).get("code") == "invalid_request",
            f"{status} {body}",
        )
        status, _, body = self.client.request(
            "POST",
            "/api/v1/notifications",
            {
                "title": "admin missing severity",
                "content": "must fail",
                "channels": [log_id],
            },
        )
        self.check(
            "管理员发送缺少 severity 返回 400",
            status == 400
            and "severity is required" in json.dumps(body, ensure_ascii=False),
            f"{status} {body}",
        )

        # Route filter and skipped filters/export.
        status, _, body = self.client.request(
            "GET",
            f"/api/v1/notifications?status=skipped&delivery_status=skipped&route_id={route_all_skipped_id}&limit=10",
        )
        skipped_filter_ids = {item.get("id") for item in body.get("items", [])} if isinstance(body, dict) else set()
        self.check(
            "通知列表支持 route_id/status=skipped/delivery_status=skipped 筛选",
            status == 200
            and all_skipped_notification_id in skipped_filter_ids
            and all(item.get("route_id") == route_all_skipped_id for item in body.get("items", [])),
            f"{status} {body}",
        )
        status, _, body = self.client.request(
            "GET",
            f"/api/v1/notifications/export?format=json&route_id={route_mixed_id}",
        )
        mixed_export_items = body.get("items", []) if isinstance(body, dict) else []
        mixed_export = next((item for item in mixed_export_items if item.get("id") == mixed_notification_id), None)
        export_skipped = [
            delivery
            for delivery in (mixed_export or {}).get("deliveries", [])
            if delivery.get("status") == "skipped"
        ]
        self.check(
            "通知 JSON 导出按路由筛选并包含跳过原因",
            status == 200
            and mixed_export is not None
            and mixed_export.get("route_name") == f"mixed-renamed-{self.suffix}"
            and len(export_skipped) == 1
            and export_skipped[0].get("skip_reason") == "severity_below_minimum"
            and not any(
                "channel_config" in delivery
                for item in mixed_export_items
                for delivery in item.get("deliveries", [])
            ),
            f"{status} {body}",
        )

        # 6. Single channel, unknown channel, disabled channel.
        status, _, body = self.send([log_id], title=f"单渠道-{self.suffix}")
        self.check(
            "单渠道发送成功",
            status == 201 and body.get("status") == "success",
            f"{status} {body}",
        )

        status, _, body = self.client.request(
            "POST",
            "/api/v1/notifications",
            {
                "title": "typo",
                "content": "unknown field must be rejected",
                "severity": "info",
                "chanels": [log_id],
            },
        )
        self.check(
            "未知 JSON 字段返回 400",
            status == 400 and "unknown field" in json.dumps(body, ensure_ascii=False),
            f"{status} {body}",
        )

        status, _, body = self.send(["does-not-exist"])
        self.check(
            "不存在的渠道返回 400",
            status == 400 and "not found" in json.dumps(body, ensure_ascii=False),
            f"{status} {body}",
        )

        status, _, body = self.client.request(
            "PATCH", f"/api/v1/channels/{webhook_ok_id}", {"enabled": False}
        )
        self.check(
            "禁用渠道成功",
            status == 200 and body.get("enabled") is False,
            f"{status} {body}",
        )
        status, _, body = self.send([webhook_ok_id])
        self.check(
            "发送到禁用渠道返回 400",
            status == 400 and "disabled" in json.dumps(body, ensure_ascii=False),
            f"{status} {body}",
        )

        # 7. channels is required: omitted or empty requests are rejected.
        for label, payload in (
            (
                "省略 channels",
                {
                    "title": f"缺少渠道-{self.suffix}",
                    "content": "must not send without channels",
                    "severity": "info",
                },
            ),
            (
                "channels 为空",
                {
                    "title": f"空渠道-{self.suffix}",
                    "content": "must not send with empty channels",
                    "severity": "info",
                    "channels": [],
                },
            ),
        ):
            status, _, body = self.client.request(
                "POST", "/api/v1/notifications", payload
            )
            self.check(
                f"{label}返回 400 且不发送",
                status == 400
                and "channels is required" in json.dumps(body, ensure_ascii=False),
                f"{status} {body}",
            )

        # 8. Query, filters and pagination.
        status, _, body = self.client.request(
            "GET",
            "/api/v1/notifications?status=partial&severity=warning&limit=1&offset=0",
        )
        self.check(
            "通知列表筛选成功",
            status == 200 and body.get("limit") == 1 and len(body.get("items", [])) == 1,
            f"{status} {body}",
        )
        self.check("筛选结果 total >= 1", body.get("total", 0) >= 1, f"{body}")
        self.check(
            "列表项不包含 deliveries",
            "deliveries" not in body.get("items", [{}])[0],
            f"{body}",
        )

        status, _, body = self.client.request("GET", "/api/v1/notifications?status=unknown")
        self.check("非法状态筛选返回 400", status == 400, f"{status} {body}")
        status, _, body = self.client.request("GET", "/api/v1/notifications?limit=abc")
        self.check("非法 limit 返回 400", status == 400, f"{status} {body}")
        status, _, body = self.client.request("GET", "/api/v1/notifications?limit=1000")
        self.check(
            "limit 上限截断为 100",
            status == 200 and body.get("limit") == 100,
            f"{status} {body}",
        )

        status, _, body = self.client.request(
            "GET", f"/api/v1/notifications/{notification_id}"
        )
        self.check(
            "通知详情包含 4 条投递",
            status == 200 and len(body.get("deliveries", [])) == 4,
            f"{status} {body}",
        )
        status, _, _ = self.client.request(
            "GET", "/api/v1/notifications/missing"
        )
        self.check("不存在的通知返回 404", status == 404, str(status))

        # 8.1 Application disable/enable, key usage and scoped idempotency.
        status, _, body = self.client.request(
            "POST", "/api/v1/applications", {"name": f"e2e-app2-{self.suffix}"}
        )
        app2_id = body.get("id") if isinstance(body, dict) else None
        self.check(
            "创建第二个应用返回 201 且默认启用",
            status == 201 and isinstance(app2_id, str) and body.get("enabled") is True,
            f"{status} {body}",
        )
        status, _, body = self.client.request("PATCH", f"/api/v1/applications/{app2_id}", {})
        self.check("应用 PATCH 空请求返回 400", status == 400, f"{status} {body}")
        status, _, body = self.client.request(
            "PATCH", "/api/v1/applications/missing", {"enabled": False}
        )
        self.check(
            "PATCH 不存在应用返回 404",
            status == 404 and body.get("error", {}).get("code") == "application_not_found",
            f"{status} {body}",
        )

        status, _, body = self.create_route(
            app_id,
            f"scope-a-{self.suffix}",
            [{"channel_id": log_id, "min_severity": "info"}],
        )
        route_scope_a_id = body.get("id") if isinstance(body, dict) else None
        self.check("创建作用域路由 A 返回 201", status == 201 and isinstance(route_scope_a_id, str), f"{status} {body}")
        status, _, body = self.create_route(
            app_id,
            f"scope-a2-{self.suffix}",
            [{"channel_id": log_id, "min_severity": "info"}],
        )
        route_scope_a2_id = body.get("id") if isinstance(body, dict) else None
        self.check("创建同应用第二个作用域路由 A2 返回 201", status == 201 and isinstance(route_scope_a2_id, str), f"{status} {body}")
        status, _, body = self.create_route(
            app2_id,
            f"scope-b-{self.suffix}",
            [{"channel_id": log_id, "min_severity": "info"}],
        )
        route_scope_b_id = body.get("id") if isinstance(body, dict) else None
        self.check("创建作用域路由 B 返回 201", status == 201 and isinstance(route_scope_b_id, str), f"{status} {body}")

        status, _, body = self.create_send_key(
            app_id, route_scope_a_id, f"scope-a-{self.suffix}"
        )
        scope_key_a_id = body.get("id") if isinstance(body, dict) else None
        scope_key_a_secret = body.get("api_key") if isinstance(body, dict) else None
        self.check("创建作用域测试密钥 A 返回 201", status == 201, str(status))
        status, _, body = self.create_send_key(
            app_id, route_scope_a2_id, f"scope-a2-{self.suffix}"
        )
        scope_key_a2_secret = body.get("api_key") if isinstance(body, dict) else None
        self.check("创建同应用另一路由密钥 A2 返回 201", status == 201, str(status))
        status, _, body = self.create_send_key(
            app2_id, route_scope_b_id, f"scope-b-{self.suffix}"
        )
        scope_key_b_secret = body.get("api_key") if isinstance(body, dict) else None
        self.check("创建作用域测试密钥 B 返回 201", status == 201, str(status))
        scope_client_a = APIClient(self.client.base_url, scope_key_a_secret)
        scope_client_a2 = APIClient(self.client.base_url, scope_key_a2_secret)
        scope_client_b = APIClient(self.client.base_url, scope_key_b_secret)

        shared_idem = f"scope-idem-{self.suffix}"
        status, _, body = self.send_via_key(
            scope_client_a,
            f"scope-A-{self.suffix}",
            "payload A",
            severity="info",
            idempotency_key=shared_idem,
        )
        scope_notif_a = body.get("id") if isinstance(body, dict) else None
        self.check(
            "应用 A 路由发送带幂等键通知返回 201",
            status == 201 and isinstance(scope_notif_a, str) and body.get("route_id") == route_scope_a_id,
            f"{status} {body}",
        )
        status, _, body = self.send_via_key(
            scope_client_a2,
            f"scope-A2-{self.suffix}",
            "payload A2",
            severity="info",
            idempotency_key=shared_idem,
        )
        scope_notif_a2 = body.get("id") if isinstance(body, dict) else None
        self.check(
            "同应用不同路由复用相同幂等键互不冲突",
            status == 201
            and isinstance(scope_notif_a2, str)
            and scope_notif_a2 != scope_notif_a
            and body.get("route_id") == route_scope_a2_id,
            f"{status} {body}",
        )
        status, _, body = self.send_via_key(
            scope_client_b,
            f"scope-B-{self.suffix}",
            "payload B",
            severity="info",
            idempotency_key=shared_idem,
        )
        scope_notif_b = body.get("id") if isinstance(body, dict) else None
        self.check(
            "应用 B 使用相同幂等键不同内容仍返回 201",
            status == 201 and isinstance(scope_notif_b, str) and scope_notif_b != scope_notif_a,
            f"{status}",
        )
        status, _, body = self.send_via_key(
            scope_client_a,
            f"scope-A-{self.suffix}",
            "payload A",
            severity="info",
            idempotency_key=shared_idem,
        )
        self.check(
            "同路由相同幂等键与内容重放首次通知",
            status == 201 and body.get("id") == scope_notif_a,
            f"{status} {body}",
        )
        status, _, body = self.create_send_key(
            app_id, route_scope_a_id, f"scope-a-rotated-{self.suffix}"
        )
        scope_key_a_rotated_secret = body.get("api_key") if isinstance(body, dict) else None
        self.check("同路由轮换密钥创建返回 201", status == 201 and isinstance(scope_key_a_rotated_secret, str), f"{status} {body}")
        scope_client_a_rotated = APIClient(self.client.base_url, scope_key_a_rotated_secret)
        status, _, body = self.send_via_key(
            scope_client_a_rotated,
            f"scope-A-{self.suffix}",
            "payload A",
            severity="info",
            idempotency_key=shared_idem,
        )
        self.check(
            "同路由密钥轮换后共享幂等作用域可重放",
            status == 201 and body.get("id") == scope_notif_a,
            f"{status} {body}",
        )
        status, _, body = self.send_via_key(
            scope_client_a,
            f"scope-A-{self.suffix}",
            "payload A changed",
            severity="info",
            idempotency_key=shared_idem,
        )
        self.check(
            "同路由同幂等键不同内容返回 409",
            status == 409 and body.get("error", {}).get("code") == "idempotency_conflict",
            f"{status} {body}",
        )
        status, _, body = self.client.request(
            "POST",
            "/api/v1/notifications",
            {
                "title": f"scope-admin-{self.suffix}",
                "content": "payload admin",
                "severity": "info",
                "channels": [log_id],
            },
            extra_headers={"Idempotency-Key": shared_idem},
        )
        scope_notif_admin = body.get("id") if isinstance(body, dict) else None
        self.check(
            "管理员作用域相同幂等键独立返回 201",
            status == 201
            and isinstance(scope_notif_admin, str)
            and scope_notif_admin not in (scope_notif_a, scope_notif_a2, scope_notif_b),
            f"{status}",
        )

        status, _, body = self.client.request("GET", "/api/v1/send-keys")
        key_items = body.get("items", []) if isinstance(body, dict) else []
        key_a_view = next((item for item in key_items if item.get("id") == scope_key_a_id), None)
        self.check(
            "发送密钥使用后记录 last_used_at 和 use_count",
            status == 200
            and key_a_view is not None
            and key_a_view.get("route_id") == route_scope_a_id
            and key_a_view.get("route_name") == f"scope-a-{self.suffix}"
            and key_a_view.get("last_used_at") is not None
            and key_a_view.get("use_count", 0) >= 1,
            f"{status} {key_a_view}",
        )

        status, _, body = self.client.request(
            "PATCH", f"/api/v1/applications/{app2_id}", {"enabled": False}
        )
        self.check(
            "禁用应用 B 返回 200",
            status == 200 and body.get("enabled") is False,
            f"{status} {body}",
        )
        status, _, _ = scope_client_b.request("GET", "/api/v1/send/context")
        self.check("停用应用的发送密钥查询上下文返回 401", status == 401, str(status))
        status, _, _ = self.send_via_key(
            scope_client_b, "blocked", "blocked", severity="info"
        )
        self.check("停用应用的发送密钥发送返回 401", status == 401, str(status))
        status, _, body = self.create_send_key(
            app2_id, route_scope_b_id, f"blocked-{self.suffix}"
        )
        self.check(
            "停用应用创建发送密钥返回 400",
            status == 400 and body.get("error", {}).get("code") == "invalid_request",
            f"{status} {body}",
        )
        status, _, body = self.client.request("GET", f"/api/v1/notifications/{scope_notif_b}")
        self.check(
            "停用应用后管理员仍可读取历史通知",
            status == 200 and body.get("application_id") == app2_id and body.get("route_id") == route_scope_b_id,
            f"{status} {body}",
        )
        status, _, body = self.client.request(
            "PATCH", f"/api/v1/applications/{app2_id}", {"enabled": True}
        )
        self.check(
            "重新启用应用 B 返回 200",
            status == 200 and body.get("enabled") is True,
            f"{status} {body}",
        )
        status, _, _ = scope_client_b.request("GET", "/api/v1/send/context")
        self.check("重新启用后发送密钥恢复可用", status == 200, str(status))

        # 8.2 Notification filters, export, delete and retry.
        wide_from = urllib.parse.quote("2020-01-01T00:00:00Z")
        wide_to = urllib.parse.quote("2099-01-01T00:00:00Z")
        status, _, body = self.client.request(
            "GET",
            f"/api/v1/notifications?from={wide_from}&to={wide_to}&delivery_status=failed&limit=10",
        )
        filtered_ids = {item.get("id") for item in body.get("items", [])} if isinstance(body, dict) else set()
        self.check(
            "通知按时间和投递状态筛选成功",
            status == 200 and notification_id in filtered_ids,
            f"{status} {body}",
        )
        status, _, body = self.client.request(
            "GET",
            f"/api/v1/notifications?channel={webhook_fail_id}&delivery_status=failed&limit=10",
        )
        same_row_ids = {item.get("id") for item in body.get("items", [])} if isinstance(body, dict) else set()
        self.check(
            "通知按渠道与失败投递同记录匹配",
            status == 200 and notification_id in same_row_ids,
            f"{status} {body}",
        )
        status, _, body = self.client.request(
            "GET", f"/api/v1/notifications?channel={log_id}&delivery_status=failed&limit=10"
        )
        log_failed_ids = {item.get("id") for item in body.get("items", [])} if isinstance(body, dict) else set()
        self.check(
            "渠道与投递状态不匹配跨投递记录",
            status == 200 and notification_id not in log_failed_ids,
            f"{status} {body}",
        )
        status, _, body = self.client.request(
            "GET",
            f"/api/v1/notifications?q={urllib.parse.quote(self.suffix)}&from={wide_from}&to={wide_to}&limit=100",
        )
        keyword_ids = {item.get("id") for item in body.get("items", [])} if isinstance(body, dict) else set()
        self.check(
            "通知关键词与时间范围筛选成功",
            status == 200 and notification_id in keyword_ids,
            f"{status} {body}",
        )
        for label, query in (
            ("非法时间筛选", "from=not-a-time"),
            ("非法投递状态筛选", "delivery_status=unknown"),
            ("关键词超长筛选", "q=" + urllib.parse.quote("a" * 101)),
        ):
            status, _, body = self.client.request("GET", f"/api/v1/notifications?{query}")
            self.check(f"{label}返回 400", status == 400, f"{status} {body}")

        status, headers, body = self.client.request(
            "GET", f"/api/v1/notifications/export?format=csv&application_id={app_id}"
        )
        csv_text = body if isinstance(body, str) else ""
        self.check(
            "通知导出 CSV 返回正确响应头和表头",
            status == 200
            and "text/csv" in headers.get("content-type", "")
            and "attachment; filename=\"notifications-" in headers.get("content-disposition", "")
            and "id,application_id,application_name,route_id,route_name,title,content,severity,status,created_at,finished_at,delivery_count,success_count,failed_count,pending_count,skipped_count,channels" in csv_text
            and "channel_config" not in csv_text
            and scope_notif_a in csv_text,
            f"{status} headers={headers}",
        )
        status, _, body = self.client.request(
            "GET", f"/api/v1/notifications/export?format=json&application_id={app_id}"
        )
        exported_items = body.get("items", []) if isinstance(body, dict) else []
        attempts_exported = any(
            delivery.get("attempts")
            for item in exported_items
            for delivery in item.get("deliveries", [])
        )
        channel_config_exported = any(
            "channel_config" in delivery
            for item in exported_items
            for delivery in item.get("deliveries", [])
        )
        self.check(
            "通知导出 JSON 包含尝试记录且不泄露渠道配置",
            status == 200
            and len(exported_items) >= 1
            and attempts_exported
            and not channel_config_exported,
            f"{status} items={len(exported_items)}",
        )
        status, _, _ = scope_client_a.request(
            "GET", "/api/v1/notifications/export?format=csv"
        )
        self.check("发送密钥访问通知导出返回 403", status == 403, str(status))

        delete_idem = f"delete-scope-{self.suffix}"
        status, _, body = self.send_via_key(
            scope_client_a,
            f"delete-me-{self.suffix}",
            "to be deleted",
            severity="info",
            idempotency_key=delete_idem,
        )
        delete_notification_id = body.get("id") if isinstance(body, dict) else None
        self.check(
            "创建待删除通知返回 201",
            status == 201 and isinstance(delete_notification_id, str),
            str(status),
        )
        status, _, _ = scope_client_a.request(
            "DELETE", f"/api/v1/notifications/{delete_notification_id}"
        )
        self.check("发送密钥访问删除通知返回 403", status == 403, str(status))
        status, _, _ = self.client.request(
            "DELETE", f"/api/v1/notifications/{delete_notification_id}"
        )
        self.check("管理员删除通知返回 204", status == 204, str(status))
        status, _, _ = self.client.request(
            "GET", f"/api/v1/notifications/{delete_notification_id}"
        )
        self.check("删除后通知详情返回 404", status == 404, str(status))
        status, _, body = self.send_via_key(
            scope_client_a,
            f"delete-me-{self.suffix}",
            "deleted then resent",
            severity="info",
            idempotency_key=delete_idem,
        )
        self.check(
            "删除通知后同作用域幂等键可重新发送",
            status == 201
            and isinstance(body, dict)
            and body.get("id") != delete_notification_id,
            f"{status}",
        )

        retry_title = f"retry-{self.suffix}"
        status, _, body = self.client.request(
            "POST",
            "/api/v1/notifications",
            {
                "title": retry_title,
                "content": "fails then retry succeeds",
                "severity": "info",
                "channels": [webhook_fail_id],
            },
        )
        retry_notification_id = body.get("id") if isinstance(body, dict) else None
        self.check(
            "创建失败 Webhook 通知返回 201 且状态 failed",
            status == 201
            and body.get("status") == "failed"
            and len(body.get("deliveries", [])) == 1
            and len(body.get("deliveries", [{}])[0].get("attempts", [])) == 1,
            f"{status} {body}",
        )
        status, _, body = self.client.request(
            "PATCH",
            f"/api/v1/channels/{webhook_fail_id}",
            {
                "config": {
                    "url": f"http://{mock_host}:{self.mocks.http_port}/ok",
                }
            },
        )
        self.check(
            "修复失败 Webhook 渠道 URL 返回 200",
            status == 200,
            f"{status} {body}",
        )
        status, _, _ = scope_client_a.request(
            "POST", f"/api/v1/notifications/{retry_notification_id}/retry"
        )
        self.check("发送密钥访问重试接口返回 403", status == 403, str(status))
        status, _, body = self.client.request(
            "POST", f"/api/v1/notifications/{retry_notification_id}/retry"
        )
        retried_delivery = (
            body.get("deliveries", [{}])[0] if isinstance(body, dict) else {}
        )
        retried_attempts = retried_delivery.get("attempts", []) if isinstance(retried_delivery, dict) else []
        self.check(
            "管理员手动重试失败渠道成功",
            status == 200
            and body.get("status") == "success"
            and retried_delivery.get("status") == "success"
            and len(retried_attempts) == 2
            and retried_attempts[0].get("status") == "failed"
            and retried_attempts[1].get("status") == "success",
            f"{status} {body}",
        )
        status, _, body = self.client.request(
            "POST", f"/api/v1/notifications/{retry_notification_id}/retry"
        )
        self.check(
            "无失败投递时重试返回 409 no_failed_deliveries",
            status == 409 and body.get("error", {}).get("code") == "no_failed_deliveries",
            f"{status} {body}",
        )
        status, _, body = self.client.request(
            "POST", "/api/v1/notifications/missing/retry"
        )
        self.check("重试不存在通知返回 404", status == 404, f"{status} {body}")

        # 8.5 QQ official bot channel through bot-bridge container and mock QQ platform.
        qq_state = self.mocks.qq_state
        qq_secret = f"e2e-qq-secret-{self.suffix}"
        qq_account_name = f"qq-account-{self.suffix}"
        status, _, body = self.client.request(
            "POST",
            "/api/v1/qqbot-accounts",
            {
                "name": qq_account_name,
                "app_id": "1000000001",
                "client_secret": qq_secret,
            },
        )
        qq_account_id = body.get("id") if isinstance(body, dict) else None
        self.check(
            "创建 QQ 机器人账号返回 201 且 secret 脱敏",
            status == 201
            and isinstance(qq_account_id, str)
            and body.get("app_id") == "1000000001"
            and body.get("client_secret") == "***"
            and qq_secret not in json.dumps(body, ensure_ascii=False),
            f"{status} {body}",
        )
        status, _, body = self.client.request("GET", "/api/v1/qqbot-accounts")
        self.check(
            "QQ 机器人账号列表不泄露 secret",
            status == 200
            and any(item.get("id") == qq_account_id for item in body.get("items", []))
            and body.get("items", [{}])[0].get("client_secret") == "***"
            and qq_secret not in json.dumps(body, ensure_ascii=False),
            f"{status} {body}",
        )
        status, _, body = self.create_channel(
            f"qq-bad-account-{self.suffix}",
            "qq_bot",
            {
                "account_id": "missing-account",
                "target_type": "group",
                "target_id": "group-openid",
            },
        )
        self.check(
            "qq_bot 渠道引用不存在账号返回 400",
            status == 400 and body.get("error", {}).get("code") == "invalid_request",
            f"{status} {body}",
        )

        qq_config = {
            "account_id": qq_account_id,
            "target_type": "group",
            "target_id": "group-openid",
            "sandbox": False,
            "timeout_seconds": 5,
        }
        status, _, body = self.create_channel(
            f"qq-channel-{self.suffix}", "qq_bot", qq_config
        )
        qq_channel_id = body.get("id") if isinstance(body, dict) else None
        self.check(
            "创建 qq_bot 渠道返回 201 且不包含账号 secret",
            status == 201
            and isinstance(qq_channel_id, str)
            and body.get("type") == "qq_bot"
            and body.get("config", {}).get("account_id") == qq_account_id
            and body.get("config", {}).get("target_type") == "group"
            and qq_secret not in json.dumps(body, ensure_ascii=False),
            f"{status} {body}",
        )
        connected = self.wait_for(
            "QQ bot-bridge account websocket",
            lambda: qq_state.snapshot()["active_ws"] >= 1,
            timeout=15,
        )
        self.check(
            "bot-bridge 同步账号并建立 QQ WebSocket 连接",
            connected,
            str(qq_state.snapshot()["active_ws"]),
        )
        qq_token_ok = any(
            isinstance(item.get("body"), dict)
            and item["body"].get("appId") == "1000000001"
            and item["body"].get("clientSecret") == qq_secret
            for item in qq_state.snapshot()["token_requests"]
        )
        self.check(
            "bot-bridge 使用同步账号凭证获取 QQ access token",
            qq_token_ok,
            str(qq_state.snapshot()["token_requests"])[:300],
        )

        qq_title = f"QQ 通知-{self.suffix}"
        qq_content = f"QQ 主动消息正文-{self.suffix}"
        status, _, body = self.client.request(
            "POST",
            "/api/v1/notifications",
            {
                "title": qq_title,
                "content": qq_content,
                "severity": "warning",
                "channels": [qq_channel_id],
            },
        )
        qq_deliveries = body.get("deliveries", []) if isinstance(body, dict) else []
        qq_delivery = qq_deliveries[0] if len(qq_deliveries) == 1 else {}
        qq_snapshot = qq_delivery.get("channel_config", {})
        self.check(
            "QQ 渠道通知投递成功且快照不含凭证",
            status == 201
            and body.get("status") == "success"
            and qq_delivery.get("channel_type") == "qq_bot"
            and qq_delivery.get("status") == "success"
            and len(qq_delivery.get("attempts", [])) == 1
            and qq_delivery.get("attempts", [{}])[0].get("status") == "success"
            and qq_snapshot.get("account_id") == qq_account_id
            and qq_snapshot.get("target_type") == "group"
            and qq_snapshot.get("target_id") == "group-openid"
            and qq_snapshot.get("sandbox") is False
            and qq_snapshot.get("timeout_seconds") == 5
            and "client_secret" not in qq_snapshot
            and "app_id" not in qq_snapshot
            and qq_secret not in json.dumps(body, ensure_ascii=False),
            f"{status} {body}",
        )
        qq_send_requests = qq_state.snapshot()["send_requests"]
        self.check(
            "Mock QQ 平台收到主动群消息请求",
            len(qq_send_requests) == 1
            and qq_send_requests[0].get("kind") == "groups"
            and qq_send_requests[0].get("target_id") == "group-openid"
            and isinstance(qq_send_requests[0].get("body"), dict)
            and set(qq_send_requests[0]["body"].keys()) == {"content", "msg_type"}
            and qq_send_requests[0]["body"].get("msg_type") == 0
            and has_send_time_footer(
                qq_send_requests[0]["body"].get("content", ""),
                f"{qq_title}\n{qq_content}",
            )
            and qq_send_requests[0].get("headers", {}).get("authorization")
            == "QQBot mock-access-token",
            str(qq_send_requests),
        )

        status, _, body = self.client.request(
            "DELETE", f"/api/v1/qqbot-accounts/{qq_account_id}"
        )
        self.check(
            "被 qq_bot 渠道引用的账号禁止删除",
            status == 409
            and body.get("error", {}).get("code") == "qq_bot_account_in_use",
            f"{status} {body}",
        )

        self.mocks.qq_state.set_fail(
            True,
            f"rejected {qq_content} {qq_secret} access_token=mock-access-token",
        )
        fail_title = f"QQ 失败-{self.suffix}"
        status, _, body = self.client.request(
            "POST",
            "/api/v1/notifications",
            {
                "title": fail_title,
                "content": qq_content,
                "severity": "info",
                "channels": [qq_channel_id],
            },
        )
        qq_fail_delivery = (
            body.get("deliveries", [{}])[0] if isinstance(body, dict) else {}
        )
        self.check(
            "QQ 平台拒绝时投递失败且错误脱敏",
            status == 201
            and body.get("status") == "failed"
            and qq_fail_delivery.get("status") == "failed"
            and len(qq_fail_delivery.get("attempts", [])) == 1
            and "22009" in qq_fail_delivery.get("error", "")
            and qq_secret not in json.dumps(body, ensure_ascii=False)
            and qq_content not in qq_fail_delivery.get("error", "")
            and "mock-access-token" not in qq_fail_delivery.get("error", ""),
            f"{status} {body}",
        )
        qq_fail_notification_id = body.get("id") if isinstance(body, dict) else None
        self.mocks.qq_state.set_fail(False)
        status, _, body = self.client.request(
            "POST", f"/api/v1/notifications/{qq_fail_notification_id}/retry"
        )
        qq_retry_delivery = (
            body.get("deliveries", [{}])[0] if isinstance(body, dict) else {}
        )
        self.check(
            "QQ 平台恢复后手动重试成功",
            status == 200
            and body.get("status") == "success"
            and qq_retry_delivery.get("status") == "success"
            and len(qq_retry_delivery.get("attempts", [])) == 2
            and qq_retry_delivery.get("attempts", [{}])[0].get("status") == "failed"
            and qq_retry_delivery.get("attempts", [{}, {}])[1].get("status") == "success",
            f"{status} {body}",
        )

        qq_skip_secret = f"e2e-qq-skip-secret-{self.suffix}"
        status, _, body = self.client.request(
            "POST",
            "/api/v1/qqbot-accounts",
            {
                "name": f"qq-skip-account-{self.suffix}",
                "app_id": "1000000002",
                "client_secret": qq_skip_secret,
            },
        )
        qq_skip_account_id = body.get("id") if isinstance(body, dict) else None
        self.check(
            "创建禁用渠道用 QQ 账号返回 201",
            status == 201 and isinstance(qq_skip_account_id, str),
            f"{status} {body}",
        )
        status, _, body = self.client.request(
            "POST",
            "/api/v1/channels",
            {
                "name": f"qq-skip-channel-{self.suffix}",
                "type": "qq_bot",
                "enabled": False,
                "config": {
                    "account_id": qq_skip_account_id,
                    "target_type": "c2c",
                    "target_id": "user-openid",
                    "timeout_seconds": 5,
                },
            },
        )
        qq_skip_channel_id = body.get("id") if isinstance(body, dict) else None
        self.check(
            "创建禁用 qq_bot 渠道返回 201",
            status == 201 and isinstance(qq_skip_channel_id, str),
            f"{status} {body}",
        )
        skip_connected = self.wait_for(
            "disabled channel account still connects",
            lambda: qq_state.snapshot()["active_ws"] >= 2,
            timeout=15,
        )
        self.check(
            "禁用 qq_bot 渠道仍保留账号连接",
            skip_connected,
            str(qq_state.snapshot()["active_ws"]),
        )
        status, _, body = self.client.request(
            "POST",
            "/api/v1/applications",
            {"name": f"qq-app-{self.suffix}"},
        )
        qq_app_id = body.get("id") if isinstance(body, dict) else None
        self.check(
            "创建 QQ 测试应用返回 201",
            status == 201 and isinstance(qq_app_id, str),
            f"{status} {body}",
        )
        status, _, body = self.create_route(
            qq_app_id,
            f"qq-skip-route-{self.suffix}",
            [{"channel_id": qq_skip_channel_id, "min_severity": "info"}],
        )
        qq_skip_route_id = body.get("id") if isinstance(body, dict) else None
        self.check(
            "创建绑定禁用 qq_bot 渠道的路由返回 201",
            status == 201 and isinstance(qq_skip_route_id, str),
            f"{status} {body}",
        )
        status, _, body = self.create_send_key(
            qq_app_id, qq_skip_route_id, f"qq-skip-key-{self.suffix}"
        )
        qq_skip_api_key = body.get("api_key") if isinstance(body, dict) else None
        self.check(
            "创建 QQ 路由发送密钥返回 201",
            status == 201 and isinstance(qq_skip_api_key, str),
            f"{status} {body}",
        )
        sends_before_skip = len(qq_state.snapshot()["send_requests"])
        qq_skip_client = APIClient(self.client.base_url, qq_skip_api_key or "")
        status, _, body = self.send_via_key(
            qq_skip_client,
            f"QQ 跳过-{self.suffix}",
            "disabled qq channel must be skipped",
            severity="info",
        )
        qq_skip_delivery = (
            body.get("deliveries", [{}])[0] if isinstance(body, dict) else {}
        )
        self.check(
            "禁用 qq_bot 渠道经路由发送记录 skipped 且不调用 bot-bridge",
            status == 201
            and body.get("status") == "skipped"
            and qq_skip_delivery.get("status") == "skipped"
            and qq_skip_delivery.get("skip_reason") == "channel_disabled"
            and len(qq_skip_delivery.get("attempts", [])) == 0
            and len(qq_state.snapshot()["send_requests"]) == sends_before_skip,
            f"{status} {body}",
        )

        # Simulate bot-bridge restart: in-memory accounts are lost, then an
        # account mutation triggers reconciliation and both connections recover
        # without relying on a send to repair state.
        restart_result = subprocess.run(
            ["docker", "restart", "bot-bridge-e2e"],
            capture_output=True,
            text=True,
            check=False,
        )
        self.check(
            "重启 bot-bridge 容器",
            restart_result.returncode == 0,
            f"rc={restart_result.returncode} err={restart_result.stderr!r}",
        )
        bridge_ready = self.wait_for(
            "bot-bridge health after restart",
            lambda: subprocess.run(
                [
                    "docker",
                    "exec",
                    "notify-hub-e2e",
                    "wget",
                    "-qO-",
                    "http://bot-bridge:8080/healthz",
                ],
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
                check=False,
            ).returncode
            == 0,
            timeout=15,
        )
        self.check("重启后 bot-bridge 健康检查恢复", bridge_ready, "healthz timeout")
        status, _, body = self.client.request(
            "PATCH",
            f"/api/v1/qqbot-accounts/{qq_account_id}",
            {"name": f"{qq_account_name}-restarted"},
        )
        self.check(
            "重启后更新账号触发同步对账",
            status == 200 and body.get("client_secret") == "***",
            f"{status} {body}",
        )
        reconnected = self.wait_for(
            "QQ accounts reconnect after bridge restart",
            lambda: qq_state.snapshot()["active_ws"] >= 2,
            timeout=15,
        )
        self.check(
            "bot-bridge 重启后账号对账自动重建全部连接",
            reconnected,
            str(qq_state.snapshot()["active_ws"]),
        )
        sends_before_reconnect = len(qq_state.snapshot()["send_requests"])
        status, _, body = self.client.request(
            "POST",
            "/api/v1/notifications",
            {
                "title": f"QQ 重连-{self.suffix}",
                "content": qq_content,
                "severity": "info",
                "channels": [qq_channel_id],
            },
        )
        self.check(
            "bot-bridge 重启并重新对账后可继续投递",
            status == 201
            and body.get("status") == "success"
            and len(qq_state.snapshot()["send_requests"]) == sends_before_reconnect + 1,
            f"{status} {body}",
        )

        before_release_ws = qq_state.snapshot()["active_ws"]
        status, _, _ = self.client.request(
            "DELETE", f"/api/v1/channels/{qq_channel_id}"
        )
        self.check("删除未绑定路由的 qq_bot 渠道返回 204", status == 204, str(status))
        status, _, _ = self.client.request(
            "DELETE", f"/api/v1/qqbot-accounts/{qq_account_id}"
        )
        self.check("删除无引用 QQ 账号返回 204", status == 204, str(status))
        released = self.wait_for(
            "QQ bot-bridge account connection release",
            lambda: qq_state.snapshot()["active_ws"] < before_release_ws,
            timeout=10,
        )
        self.check(
            "删除渠道与账号后 bot-bridge 释放对应连接",
            released,
            f"before={before_release_ws} after={qq_state.snapshot()['active_ws']}",
        )

        # 8.6 Container and network safety checks for bot-bridge.
        port_result = subprocess.run(
            ["docker", "port", "bot-bridge-e2e"],
            capture_output=True,
            text=True,
            check=False,
        )
        self.check(
            "bot-bridge 未发布宿主机端口（docker port 为空）",
            port_result.returncode == 0 and port_result.stdout.strip() == "",
            f"rc={port_result.returncode} out={port_result.stdout!r} err={port_result.stderr!r}",
        )
        inspect_result = subprocess.run(
            [
                "docker",
                "inspect",
                "bot-bridge-e2e",
                "--format",
                "{{json .HostConfig.PortBindings}}",
            ],
            capture_output=True,
            text=True,
            check=False,
        )
        self.check(
            "bot-bridge PortBindings 为空",
            inspect_result.returncode == 0
            and inspect_result.stdout.strip() in ("", "{}", "null"),
            f"rc={inspect_result.returncode} out={inspect_result.stdout!r} err={inspect_result.stderr!r}",
        )
        network_result = subprocess.run(
            [
                "docker",
                "network",
                "inspect",
                "notify-hub-e2e_default",
                "--format",
                "{{range .Containers}}{{.Name}} {{end}}",
            ],
            capture_output=True,
            text=True,
            check=False,
        )
        network_names = sorted(network_result.stdout.split())
        self.check(
            "notify-hub-e2e_default 网络成员仅为 notify-hub 与 bot-bridge",
            network_result.returncode == 0
            and network_names == ["bot-bridge-e2e", "notify-hub-e2e"],
            f"rc={network_result.returncode} names={network_names} err={network_result.stderr!r}",
        )
        security_result = subprocess.run(
            [
                "docker",
                "inspect",
                "bot-bridge-e2e",
                "--format",
                "{{.HostConfig.ReadonlyRootfs}}|{{.HostConfig.CapDrop}}|{{.Config.User}}",
            ],
            capture_output=True,
            text=True,
            check=False,
        )
        security_parts = security_result.stdout.strip().split("|")
        self.check(
            "bot-bridge 只读根文件系统、去全部 capability 且以 10001 运行",
            security_result.returncode == 0
            and len(security_parts) == 3
            and security_parts[0] == "true"
            and "ALL" in security_parts[1]
            and security_parts[2] == "10001:10001",
            f"rc={security_result.returncode} out={security_result.stdout!r} err={security_result.stderr!r}",
        )
        bridge_health = subprocess.run(
            [
                "docker",
                "exec",
                "notify-hub-e2e",
                "wget",
                "-qO-",
                "http://bot-bridge:8080/healthz",
            ],
            capture_output=True,
            text=True,
            check=False,
        )
        self.check(
            "notify-hub 可通过专用网络访问 bot-bridge /healthz",
            bridge_health.returncode == 0
            and json.loads(bridge_health.stdout or "{}").get("status") == "ok",
            f"rc={bridge_health.returncode} out={bridge_health.stdout!r} err={bridge_health.stderr!r}",
        )

        # 9. Request size and malformed JSON.
        large = {
            "title": "too-large",
            "content": "x" * (1024 * 1024 + 100),
            "severity": "info",
            "channels": [log_id],
        }
        status, _, _ = self.client.request("POST", "/api/v1/notifications", large)
        self.check("超过 1MiB 请求体返回 413", status == 413, str(status))
        status, _, _ = self.client.request(
            "POST", "/api/v1/notifications", raw=b"{not-json"
        )
        self.check("非法 JSON 返回 400", status == 400, str(status))

        # 10. Route-bound channel cannot be deleted; an unbound channel still
        # cascades related notifications when deleted.
        status, _, body = self.client.request("DELETE", f"/api/v1/channels/{log_id}")
        self.check(
            "路由绑定中的渠道删除返回 409 channel_in_use",
            status == 409 and body.get("error", {}).get("code") == "channel_in_use",
            f"{status} {body}",
        )
        status, _, body = self.create_channel(
            f"deletable-{self.suffix}", "log", {"level": "info"}
        )
        deletable_channel_id = body.get("id") if isinstance(body, dict) else None
        self.check("创建待删除渠道返回 201", status == 201 and isinstance(deletable_channel_id, str), f"{status} {body}")
        status, _, body = self.client.request(
            "POST",
            "/api/v1/notifications",
            {
                "title": f"delete-channel-{self.suffix}",
                "content": "will be cascade deleted with channel",
                "severity": "info",
                "channels": [deletable_channel_id],
            },
        )
        cascade_notification_id = body.get("id") if isinstance(body, dict) else None
        self.check("创建待级联删除通知返回 201", status == 201 and isinstance(cascade_notification_id, str), f"{status} {body}")
        status, _, _ = self.client.request("DELETE", f"/api/v1/channels/{deletable_channel_id}")
        self.check("删除未绑定路由的渠道返回 204", status == 204, str(status))
        status, _, _ = self.client.request("GET", f"/api/v1/channels/{deletable_channel_id}")
        self.check("删除后查询返回 404", status == 404, str(status))
        status, _, _ = self.client.request("DELETE", f"/api/v1/channels/{deletable_channel_id}")
        self.check("重复删除返回 404", status == 404, str(status))
        status, _, _ = self.client.request("GET", f"/api/v1/notifications/{cascade_notification_id}")
        self.check("删除渠道后关联通知记录返回 404", status == 404, str(status))

        print(f"\nE2E 结果: PASS={self.passed} FAIL={self.failed}")
        return self.failed == 0


def free_port():
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


def compose_command():
    return [
        "docker",
        "compose",
        "-p",
        PROJECT,
        "-f",
        str(ROOT / "compose.yaml"),
        "-f",
        str(ROOT / "compose.e2e.yaml"),
    ]


def run_command(command, env, check=True, capture=False):
    kwargs = {
        "cwd": ROOT,
        "env": env,
        "check": check,
    }
    if capture:
        kwargs["stdout"] = subprocess.PIPE
        kwargs["stderr"] = subprocess.STDOUT
        kwargs["text"] = True
    return subprocess.run(command, **kwargs)


def image_exists(image=IMAGE):
    result = subprocess.run(
        ["docker", "image", "inspect", image],
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
    )
    return result.returncode == 0


def required_images_exist():
    return image_exists(IMAGE) and image_exists("bot-bridge:e2e")


def build_image(env):
    command = compose_command() + ["build"]
    for name in PROXY_VARS:
        value = env.get(name)
        if value:
            command += ["--build-arg", f"{name}={value}"]
    print("==> 构建测试镜像", flush=True)
    run_command(command, env)


def compose_down(env):
    run_command(
        compose_command() + ["down", "--remove-orphans"],
        env,
        check=False,
        capture=True,
    )


def wait_for_health(base_url, timeout=90):
    deadline = time.time() + timeout
    last_error = None
    while time.time() < deadline:
        try:
            with urllib.request.urlopen(base_url + "/healthz", timeout=2) as resp:
                if resp.status == 200:
                    return
        except Exception as exc:  # noqa: BLE001 - report the last connection error
            last_error = exc
        time.sleep(0.5)
    raise RuntimeError(f"服务在 {timeout}s 内未就绪: {last_error}")


def print_compose_logs(env):
    for service in ("notify-hub", "bot-bridge"):
        run_command(
            compose_command() + ["logs", "--no-color", "--tail=100", service],
            env,
            check=False,
        )


def parse_args():
    parser = argparse.ArgumentParser(description="notify-hub 端到端测试")
    parser.add_argument(
        "--build",
        action="store_true",
        help="先重新构建 notify-hub:e2e 镜像再测试",
    )
    parser.add_argument(
        "--keep",
        action="store_true",
        help="测试结束后保留容器、临时数据目录和 Mock 日志，便于排查问题",
    )
    parser.add_argument(
        "--timeout",
        type=int,
        default=90,
        help="等待服务健康检查的超时时间，默认 90 秒",
    )
    return parser.parse_args()


def main():
    args = parse_args()

    result = subprocess.run(
        ["docker", "compose", "version"],
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
    )
    if result.returncode != 0:
        print("错误: 需要 Docker Compose v2", file=sys.stderr)
        return 1

    mock_dir = Path(tempfile.mkdtemp(prefix="notify-hub-e2e-"))
    data_dir = mock_dir / "data"
    data_dir.mkdir()
    # The container runs as UID/GID 10001. The temporary e2e directory is
    # disposable, so world-writable is acceptable here; production docs require
    # chown 10001:10001 instead.
    os.chmod(data_dir, 0o777)
    api_port = free_port()
    base_url = f"http://127.0.0.1:{api_port}"
    env = os.environ.copy()
    env.update(
        {
            "NOTIFY_SECRET_KEY": secrets.token_hex(32),
            "NOTIFY_SECRET_KEY_FILE": "",
            "NOTIFY_ADMIN_USERNAME": "admin",
            "NOTIFY_ADMIN_PASSWORD": "",
            "NOTIFY_ADMIN_PASSWORD_FILE": "",
            "NOTIFY_BIND_ADDR": "127.0.0.1",
            "NOTIFY_DATA_DIR": str(data_dir),
            "NOTIFY_PORT": str(api_port),
            "NOTIFY_LOG_FORMAT": "json",
            "NOTIFY_LOG_LEVEL": "info",
        }
    )

    mocks = Mocks(mock_dir)
    mocks.start()
    env["QQ_MOCK_HTTP_PORT"] = str(mocks.qq_http_port)
    print(f"==> Mock 日志目录: {mock_dir}", flush=True)
    print(f"==> API: {base_url}", flush=True)

    success = False
    try:
        compose_down(env)
        if args.build or not required_images_exist():
            build_image(env)

        print("==> 启动隔离的 Docker Compose 环境", flush=True)
        run_command(compose_command() + ["up", "-d", "--remove-orphans"], env)
        wait_for_health(base_url, timeout=args.timeout)

        print("==> 运行端到端测试", flush=True)
        client = APIClient(base_url, "")
        suite = Suite(client, mocks, mock_dir)
        success = suite.run()
    except subprocess.CalledProcessError as exc:
        print(f"\n错误: 命令执行失败 (exit={exc.returncode})", file=sys.stderr)
        print_compose_logs(env)
    except Exception as exc:  # noqa: BLE001 - top-level test runner
        print(f"\n错误: {exc}", file=sys.stderr)
        print_compose_logs(env)
    finally:
        mocks.stop()
        if not args.keep:
            compose_down(env)
            shutil.rmtree(mock_dir, ignore_errors=True)
        else:
            print("\n==> 已保留测试环境（--keep）")
            print(f"    容器: docker ps --filter name=notify-hub-e2e")
            print(f"    日志: {mock_dir}")
            print(
                "    清理: docker compose -p notify-hub-e2e "
                f"-f {ROOT / 'compose.yaml'} -f {ROOT / 'compose.e2e.yaml'} down"
            )

    return 0 if success else 1


if __name__ == "__main__":
    sys.exit(main())
