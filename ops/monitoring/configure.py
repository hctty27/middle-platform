"""Render the Compose configuration offline. No third-party dependencies."""
import json
import ipaddress
import os
import re
from pathlib import Path
from urllib.parse import urlsplit

SERVICES = {
    "8201": "config-center", "8202": "config-center",
    "8211": "sdk-core", "8212": "sdk-core",
    "8221": "sdk-service", "8222": "sdk-service",
    "8223": "sdk-service", "8224": "sdk-service",
    "8231": "sdk-admin", "8241": "analytics-service", "8251": "analytics-service", "8291": "config-center-access",
}


def config(env):
    targets, seen = [], set()

    def add(host, ports, remote, direct=False):
        if not direct and not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9.-]*:[0-9]{1,5}", host):
            raise ValueError("invalid metrics endpoint")
        if not direct and not 1 <= int(host.split(":")[1]) <= 65535:
            raise ValueError("invalid metrics port")
        for port in ports.split(","):
            name = host.split(":")[0].lower() + ":" + port
            if port not in SERVICES or name in seen:
                raise ValueError("unknown or duplicated service port")
            seen.add(name)
            targets.append({
                "targets": [f"{host}:{10000 + int(port)}" if direct else (host if remote else name)],
                "labels": {
                    "service": SERVICES[port], "instance": name,
                    "__scheme__": "https" if remote or direct else "http",
                    "__metrics_path__": "/metrics/" + port if remote else "/metrics",
                },
            })

    local = env.get("MP_LOCAL_PORTS", "").strip()
    if local:
        add("127.0.0.1:9090", local, False)
    for item in env.get("MP_REMOTE_TARGETS", "").split():
        host, ports = item.split("=", 1)
        add(host, ports, True)
    direct = env.get("MP_DIRECT_TARGETS", "").strip()
    if direct and env.get("MP_REMOTE_TARGETS", "").strip():
        raise ValueError("choose either direct TLS or proxy targets")
    for item in direct.split():
        host, ports = item.split("=", 1)
        ip = ipaddress.IPv4Address(host)
        if not any(ip in ipaddress.ip_network(n) for n in ("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "127.0.0.0/8")):
            raise ValueError("direct metrics targets must use private IPv4")
        add(host, ports, False, True)
    if not targets:
        raise ValueError("configure MP_LOCAL_PORTS or MP_REMOTE_TARGETS")
    jobs = [{"job_name": "middle-platform", "authorization": {"credentials_file": "/generated/mp.token"},
             "follow_redirects": False, "static_configs": targets}]
    if direct:
        jobs[0]["tls_config"] = {"ca_file": "/trust/metrics-ca.pem", "min_version": "TLS12"}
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
