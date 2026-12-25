"""Render the Compose configuration offline. No third-party dependencies."""
import json
import os
import re
from pathlib import Path
from urllib.parse import urlsplit

SERVICES = {
    "8201": "config-center", "8202": "config-center",
    "8211": "sdk-core", "8212": "sdk-core",
    "8221": "sdk-service", "8222": "sdk-service",
    "8223": "sdk-service", "8224": "sdk-service",
    "8231": "sdk-admin", "8241": "analytics-service", "8291": "config-center-access",
}


def config(env):
    targets, seen = [], set()

    def add(host, ports, remote):
        if not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9.-]*:[0-9]{1,5}", host):
            raise ValueError("invalid metrics endpoint")
        if not 1 <= int(host.split(":")[1]) <= 65535:
            raise ValueError("invalid metrics port")
        for port in ports.split(","):
            if port not in SERVICES or (host, port) in seen:
                raise ValueError("unknown or duplicated service port")
            seen.add((host, port))
            name = host.split(":")[0] + ":" + port
            targets.append({
                "targets": [host if remote else name],
                "labels": {
                    "service": SERVICES[port], "instance": name,
                    "__scheme__": "https" if remote else "http",
                    "__metrics_path__": "/metrics/" + port if remote else "/metrics",
                },
            })

    local = env.get("MP_LOCAL_PORTS", "").strip()
    if local:
        add("127.0.0.1:9090", local, False)
    for item in env.get("MP_REMOTE_TARGETS", "").split():
        host, ports = item.split("=", 1)
        add(host, ports, True)
    if not targets:
        raise ValueError("configure MP_LOCAL_PORTS or MP_REMOTE_TARGETS")
    jobs = [{"job_name": "middle-platform", "authorization": {"credentials_file": "/generated/mp.token"},
             "follow_redirects": False, "static_configs": targets}]
    if env.get("MP_NODE_TARGETS"):
        if env["MP_NODE_TARGETS"] != "127.0.0.1:9100":
            raise ValueError("only the local node exporter is supported")
        jobs.append({"job_name": "mp-infra", "static_configs": [
            {"targets": ["127.0.0.1:9100"], "labels": {"service": "node"}}]})
    return {
        "global": {"scrape_interval": "15s", "scrape_timeout": "5s", "evaluation_interval": "15s"},
        "rule_files": ["/generated/rules.yml"],
        "alerting": {"alertmanagers": [{"static_configs": [{"targets": ["127.0.0.1:9093"]}]}]},
        "scrape_configs": jobs,
    }


def save(name, text):
    dest = Path("/generated") / name
    tmp = dest.with_suffix(".tmp")
    tmp.write_text(text)
    tmp.chmod(0o400)
    os.chown(tmp, 65534, 65534)
    tmp.replace(dest)


if __name__ == "__main__":
    os.umask(0o077)
    token = os.environ["MP_METRICS_TOKEN"]
    if len(token) < 32 or not token.isascii() or not token.isprintable() or " " in token:
        raise SystemExit("MP_METRICS_TOKEN must have at least 32 printable ASCII characters without spaces")
    data = config(os.environ)
    url = urlsplit(os.getenv("FEISHU_WEBHOOK", ""))
    if url.geturl():
        if url.scheme != "https" or url.netloc != "open.feishu.cn" or not url.path.startswith("/open-apis/bot/v2/hook/"):
            raise SystemExit("invalid webhook")
        alerts = Path("/alertmanager.yml").read_text()
    else:
        alerts = json.dumps({"route": {"receiver": "disabled"}, "receivers": [{"name": "disabled"}]})
    save("mp.token", token)
    save("rules.yml", Path("/rules.yml").read_text())
    save("alertmanager.yml", alerts)
    save("prometheus.yml", json.dumps(data))
    print("Rendered monitoring configuration for", len(data["scrape_configs"][0]["static_configs"]), "instances")
