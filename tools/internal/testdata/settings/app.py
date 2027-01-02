"""Local settings service and database checks for the feature scope test."""

import os
import subprocess
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
from urllib.parse import parse_qs, urlsplit

VALUES = {"profile": "Ada", "theme": "dark"}


class Settings(BaseHTTPRequestHandler):
    def page(self, content, status=200):
        self.send_response(status)
        self.send_header("Content-Type", "text/html; charset=utf-8")
        self.end_headers()
        self.wfile.write(f"<!doctype html><title>Settings</title><main>{content}</main>".encode())

    def do_GET(self):
        if self.path == "/":
            return self.page("Settings")
        feature, _, view = urlsplit(self.path).path.strip("/").partition("/")
        if feature not in VALUES:
            return self.send_error(404)
        if not view:
            return self.page(
                f'<form action="/{feature}/save" method="post">'
                f'<label>{feature}<input name="value" value="{VALUES[feature]}"></label>'
                f'<button>Save {feature}</button></form>'
            )
        if view == "retry" and not urlsplit(self.path).query:
            return self.page("Unavailable", 503)
        if view in ("saved", "retry"):
            return self.page("Settings saved" if view == "saved" else "Retry available")
        self.send_error(404)

    def do_POST(self):
        feature = self.path.split("/")[1]
        if feature not in VALUES or self.path != f"/{feature}/save":
            return self.send_error(404)
        body = self.rfile.read(int(self.headers["Content-Length"])).decode()
        value = parse_qs(body).get("value", [None])[0]
        mode = Path(f"/app/{feature}.txt").read_text().strip()
        if value != VALUES[feature]:
            return self.send_error(400)
        if mode == "online":
            result = subprocess.run(
                ["psql", "-d", os.environ["DATABASE_URL"], "-X", "-v", "ON_ERROR_STOP=1",
                 "-v", f"name={feature}", "-v", f"value={value}"],
                input="INSERT INTO settings VALUES (:'name', :'value') ON CONFLICT DO NOTHING;",
                text=True, check=False,
            )
            if result.returncode:
                return self.send_error(500)
        self.send_response(303)
        self.send_header("Location", f"/{feature}/" + ("retry" if mode == "offline" else "saved"))
        self.end_headers()


if __name__ == "__main__":
    HTTPServer(("0.0.0.0", 3000), Settings).serve_forever()
