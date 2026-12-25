#!/usr/bin/env bash
# Only run on disposable GitHub-hosted runners.
set -euo pipefail
[[ ${GITHUB_ACTIONS:-} == true && ${RUNNER_ENVIRONMENT:-} == github-hosted ]]
export COMPOSE_PROJECT_NAME="monitor-ci-${GITHUB_RUN_ID}"
export MP_METRICS_TOKEN="$(openssl rand -hex 32)"
export MP_LOCAL_PORTS=8221
export MP_REMOTE_TARGETS="app1.invalid:9443=8211,8212 app2.invalid:9443=8221"
export FEISHU_WEBHOOK='' FEISHU_SECRET=''
python3 -u - <<'PY' &
from http.server import BaseHTTPRequestHandler, HTTPServer
import os
class Probe(BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path != "/metrics" or self.headers.get("Authorization") != "Bearer "+os.environ["MP_METRICS_TOKEN"]:
            self.send_error(403)
            return
        self.send_response(200)
        self.send_header("Content-Type","text/plain; version=0.0.4")
        self.end_headers()
        self.wfile.write(b"mp_compose_probe 42\n")
HTTPServer(("127.0.0.1",8221),Probe).serve_forever()
PY
pid=$!
cleanup() {
  if [[ $? != 0 ]]; then docker compose ps -a; docker compose logs --tail=30; fi
  kill "$pid" || true
  docker compose down -v
}
trap cleanup EXIT
docker compose config -q
docker compose up -d --build
docker compose exec -T prometheus promtool check config /generated/prometheus.yml
docker compose exec -T alertmanager amtool check-config /generated/alertmanager.yml
for i in {1..40}; do
  if curl -fsS 'http://127.0.0.1:9090/api/v1/query?query=mp_compose_probe' | grep -q '"42"'; then break; fi
  sleep 2
done
curl -fsS 'http://127.0.0.1:9090/api/v1/query?query=mp_compose_probe' | grep -q '"42"'
curl -fsS 'http://127.0.0.1:9090/api/v1/targets' | python3 -c '
import sys,json
t = json.load(sys.stdin)["data"]["activeTargets"]
assert len(t)==4,t
assert any(r["scrapeUrl"]=="https://app1.invalid:9443/metrics/8212" and r["labels"]["instance"]=="app1.invalid:8212" for r in t), t
'
for svc in prometheus alertmanager feishu; do
  for i in {1..20}; do
    if [[ $(docker inspect -f '{{.State.Health.Status}}' "$(docker compose ps -q "$svc")") == healthy ]]; then break; fi
    sleep 2
  done
  test "$(docker inspect -f '{{.State.Health.Status}}' "$(docker compose ps -q "$svc")")" = healthy
done
curl -fsS http://127.0.0.1:9097/health
sleep 1
ts=$(date +%s)
docker compose restart prometheus
curl -fsS --retry 15 --retry-delay 2 --retry-all-errors "http://127.0.0.1:9090/api/v1/query?query=mp_compose_probe&time=$ts" | grep -q '"42"'
