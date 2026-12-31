#!/usr/bin/env python3
"""Test-only mock bot-bridge for browser E2E.

This is never deployed. It simulates QR binding sessions, observed targets and
account status for the browser test; credentials are fake and only kept in
memory.
"""

import argparse
import json
import threading
import time
from datetime import datetime, timedelta, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import unquote, urlparse

LOCK = threading.Lock()
STATE = {
    "next_session": 0,
    "sessions": {},
    "deleted": [],
    "target_requests": [],
}


def iso_now(offset_seconds=0):
    value = datetime.now(timezone.utc) + timedelta(seconds=offset_seconds)
    return value.strftime("%Y-%m-%dT%H:%M:%S.") + f"{value.microsecond // 1000:03d}Z"


def json_response(handler, status, payload):
    body = json.dumps(payload, separators=(",", ":")).encode("utf-8")
    handler.send_response(status)
    handler.send_header("Content-Type", "application/json; charset=utf-8")
    handler.send_header("Content-Length", str(len(body)))
    handler.send_header("Cache-Control", "no-store")
    handler.end_headers()
    handler.wfile.write(body)


def error_response(handler, status, code, message):
    json_response(handler, status, {"error": {"code": code, "message": message}})


class MockBridgeHandler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, format, *args):  # noqa: A002
        return

    def _segments(self):
        path = urlparse(self.path).path
        return [unquote(part) for part in path.split("/") if part]

    def _read_body(self):
        length = int(self.headers.get("Content-Length", "0") or "0")
        if length <= 0:
            return None
        raw = self.rfile.read(length)
        return json.loads(raw.decode("utf-8")) if raw else None

    def do_GET(self):
        segments = self._segments()
        if segments == ["__mock", "state"]:
            with LOCK:
                payload = {
                    "next_session": STATE["next_session"],
                    "deleted": list(STATE["deleted"]),
                    "sessions": [
                        {
                            "id": session["id"],
                            "polls": session["polls"],
                            "deleted": session["deleted"],
                            "served": session["served"],
                        }
                        for session in STATE["sessions"].values()
                    ],
                    "target_requests": list(STATE["target_requests"]),
                }
            json_response(self, 200, payload)
            return

        if (
            len(segments) == 5
            and segments[:3] == ["internal", "qqbot", "accounts"]
            and segments[4] == "observed-targets"
        ):
            account_key = segments[3]
            with LOCK:
                STATE["target_requests"].append(account_key)
            json_response(
                self,
                200,
                {
                    "groups": [
                        {
                            "id": "mock-group-openid-1",
                            "last_seen_at": iso_now(-30),
                        }
                    ],
                    "c2c": [
                        {
                            "id": "mock-user-openid-1",
                            "last_seen_at": iso_now(-10),
                        }
                    ],
                },
            )
            return

        if (
            len(segments) == 5
            and segments[:3] == ["internal", "qqbot", "accounts"]
            and segments[4] == "status"
        ):
            account_key = segments[3]
            json_response(
                self,
                200,
                {
                    "account_key": account_key,
                    "state": "connected",
                },
            )
            return

        if (
            len(segments) == 4
            and segments[:3] == ["internal", "qqbot", "bind-sessions"]
        ):
            session_id = segments[3]
            with LOCK:
                session = STATE["sessions"].get(session_id)
                if session is None or session["deleted"]:
                    error_response(self, 404, "bind_session_expired", "bind session expired")
                    return
                session["polls"] += 1
                polls = session["polls"]
                number = session["number"]
                if session["served"]:
                    error_response(self, 404, "bind_session_expired", "bind session expired")
                    return
                if number % 4 == 0:
                    qr_url = session["qr_url"]
                    if polls > 1:
                        qr_url = f"https://q.qq.com/connect?task=mock-{number}-refreshed"
                    json_response(
                        self,
                        200,
                        {
                            "status": "pending",
                            "qr_url": qr_url,
                            "expires_at": session["expires_at"],
                        },
                    )
                    return
                if polls <= 1:
                    json_response(
                        self,
                        200,
                        {
                            "status": "pending",
                            "qr_url": session["qr_url"],
                            "expires_at": session["expires_at"],
                        },
                    )
                    return
                if number % 3 == 0:
                    session["served"] = True
                    error_response(self, 410, "bind_session_expired", "bind session expired")
                    return
                session["served"] = True
                app_id = str(1000000200 + number)
                secret = f"mock-scanned-secret-{number}"
            json_response(
                self,
                200,
                {
                    "status": "succeeded",
                    "app_id": app_id,
                    "client_secret": secret,
                },
            )
            return

        error_response(self, 404, "not_found", "route not found")

    def do_POST(self):
        segments = self._segments()
        if segments == ["internal", "qqbot", "bind-sessions"]:
            self._read_body()
            with LOCK:
                STATE["next_session"] += 1
                number = STATE["next_session"]
                session_id = f"mock-bind-{number}"
                session = {
                    "id": session_id,
                    "number": number,
                    "polls": 0,
                    "deleted": False,
                    "served": False,
                    "qr_url": f"https://q.qq.com/connect?task=mock-{number}",
                    "expires_at": iso_now(300),
                }
                STATE["sessions"][session_id] = session
            json_response(
                self,
                201,
                {
                    "id": session_id,
                    "qr_url": session["qr_url"],
                    "expires_at": session["expires_at"],
                },
            )
            return
        error_response(self, 404, "not_found", "route not found")

    def do_PUT(self):
        segments = self._segments()
        if (
            len(segments) == 4
            and segments[:3] == ["internal", "qqbot", "accounts"]
        ):
            self._read_body()
            self.send_response(204)
            self.send_header("Cache-Control", "no-store")
            self.send_header("Content-Length", "0")
            self.end_headers()
            return
        error_response(self, 404, "not_found", "route not found")

    def do_DELETE(self):
        segments = self._segments()
        if (
            len(segments) == 4
            and segments[:3] == ["internal", "qqbot", "accounts"]
        ):
            self.send_response(204)
            self.send_header("Cache-Control", "no-store")
            self.send_header("Content-Length", "0")
            self.end_headers()
            return
        if (
            len(segments) == 4
            and segments[:3] == ["internal", "qqbot", "bind-sessions"]
        ):
            session_id = segments[3]
            with LOCK:
                session = STATE["sessions"].get(session_id)
                if session is not None:
                    session["deleted"] = True
                    if session_id not in STATE["deleted"]:
                        STATE["deleted"].append(session_id)
            self.send_response(204)
            self.send_header("Cache-Control", "no-store")
            self.send_header("Content-Length", "0")
            self.end_headers()
            return
        error_response(self, 404, "not_found", "route not found")


def main():
    parser = argparse.ArgumentParser(description="Mock bot-bridge for browser E2E")
    parser.add_argument("--host", default="127.0.0.1")
    parser.add_argument("--port", type=int, default=18082)
    args = parser.parse_args()
    server = ThreadingHTTPServer((args.host, args.port), MockBridgeHandler)
    server.daemon_threads = True
    try:
        server.serve_forever(poll_interval=0.2)
    except KeyboardInterrupt:
        pass
    finally:
        server.server_close()


if __name__ == "__main__":
    main()
