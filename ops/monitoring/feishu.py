"""Loopback-only Alertmanager receiver for a Feishu custom bot. Python 3.9+."""
import base64
import hmac
import json
import os
import time
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import urlsplit


def message(payload, secret=""):
    rows = ["研发中台 · 系统监控"]
    for alert in payload["alerts"][:30]:
        labels = alert["labels"]
        status = "恢复" if alert["status"] == "resolved" else "告警"
        source = " ".join(labels.get(k, "") for k in ("service", "instance", "route"))
        rows.append("【%s】%s %s\n%s" % (
            status, labels.get("severity", ""), source.strip(),
            alert.get("annotations", {}).get("summary", labels.get("alertname", ""))))
    data = {"msg_type": "text", "content": {"text": "\n".join(rows)[:4500]}}
    if secret:
        stamp = str(int(time.time()))
        key = (stamp + "\n" + secret).encode()
        data.update(timestamp=stamp, sign=base64.b64encode(hmac.digest(key, b"", "sha256")).decode())
    return data


class Receiver(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_GET(self):
        self.send_response(204 if self.path == "/health" else 404)
        self.end_headers()

    def do_POST(self):
        if self.path != "/alerts":
            return self.send_error(404)
        if not os.getenv("FEISHU_WEBHOOK"):
            return self.send_error(503)
        try:
            length = int(self.headers.get("Content-Length", "0"))
            if not 0 < length <= 512 * 1024:
                return self.send_error(413)
            body = message(json.loads(self.rfile.read(length)), os.getenv("FEISHU_SECRET"))
            req = urllib.request.Request(os.environ["FEISHU_WEBHOOK"],
                                         json.dumps(body).encode(), {"Content-Type": "application/json"})
            with urllib.request.urlopen(req, timeout=5) as reply:
                value = json.load(reply)
                if value.get("code", value.get("StatusCode")) != 0:
                    return self.send_error(503)
        except Exception:
            return self.send_error(503)
        self.send_response(204)
        self.end_headers()


if __name__ == "__main__":
    url = urlsplit(os.getenv("FEISHU_WEBHOOK", ""))
    if url.geturl() and (url.scheme != "https" or url.netloc != "open.feishu.cn" or not url.path.startswith("/open-apis/bot/v2/hook/")):
        raise SystemExit("Invalid Feishu webhook URL")
    ThreadingHTTPServer(("127.0.0.1", 9097), Receiver).serve_forever()
