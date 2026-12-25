#!/usr/bin/env bash
# Only run on disposable GitHub-hosted runners.
set -euo pipefail
[[ ${GITHUB_ACTIONS:-} == true && ${RUNNER_ENVIRONMENT:-} == github-hosted ]]
export COMPOSE_PROJECT_NAME="monitor-ci-${GITHUB_RUN_ID}"
export MP_METRICS_TOKEN="$(openssl rand -hex 32)"
export MP_LOCAL_PORTS=8221
export MP_REMOTE_TARGETS="127.0.0.2:9443=8221"
export COMPOSE_PROFILES=node MP_NODE_TARGETS=127.0.0.1:9100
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
  docker rm -f "$COMPOSE_PROJECT_NAME-nginx" || true
}
trap cleanup EXIT
# Exercise both Nginx templates using a disposable trusted test certificate.
testdir=$(mktemp -d)
chmod 755 "$testdir"
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj '/CN=localhost' \
  -addext 'subjectAltName=IP:127.0.0.2,IP:127.0.0.1' \
  -keyout "$testdir/test.key" -out "$testdir/test.crt" 2>/dev/null
query_token=$(openssl rand -hex 32)
sed -e 's/10\.0\.0\.11/127.0.0.2/g' -e 's/10\.0\.0\.10/127.0.0.1/g' \
  -e 's@app1.fullchain.pem@test.crt@g' -e 's@app1.key@test.key@g' \
  metrics-nginx.conf.example > "$testdir/metrics.conf"
sed -e 's/10\.0\.0\.1[01]/127.0.0.1/g' -e "s/REPLACE_WITH_PRIVATE_QUERY_TOKEN/$query_token/" \
  -e 's@monitor.fullchain.pem@test.crt@g' -e 's@monitor.key@test.key@g' \
  query-nginx.conf.example > "$testdir/query.conf"
mkdir -p trust
bash private-cert.sh 127.0.0.2 "$testdir/direct"
cp "$testdir/direct/host.crt" trust/metrics-ca.pem
chmod 644 trust/metrics-ca.pem
cat > "$testdir/direct.conf" <<'EOF'
server {
    listen 127.0.0.2:18251 ssl;
    ssl_certificate /etc/nginx/tls/direct/host.crt;
    ssl_certificate_key /etc/nginx/tls/direct/host.key;
    location = /metrics { proxy_pass http://127.0.0.1:8221; }
}
EOF
docker run -d --network host --name "$COMPOSE_PROJECT_NAME-nginx" \
  -v "$testdir:/etc/nginx/tls:ro" -v "$testdir:/etc/nginx/conf.d:ro" nginx:1.28-alpine
cat > "$testdir/override.yml" <<EOF
services:
  prometheus:
    environment:
      SSL_CERT_FILE: /ci.crt
    volumes:
      - $testdir/test.crt:/ci.crt:ro
EOF
export COMPOSE_FILE="docker-compose.yml:$testdir/override.yml"
docker compose config -q
docker compose up -d --build
docker compose exec -T prometheus promtool check config /generated/prometheus.yml
docker compose exec -T alertmanager amtool check-config /generated/alertmanager.yml
for i in {1..40}; do
  if curl -fsS 'http://127.0.0.1:9090/api/v1/query?query=mp_compose_probe' | python3 -c 'import sys,json; sys.exit(len(json.load(sys.stdin)["data"]["result"]) != 2)'; then break; fi
  sleep 2
done
curl -fsS 'http://127.0.0.1:9090/api/v1/query?query=mp_compose_probe' | grep -q '"42"'
curl -fsS 'http://127.0.0.1:9090/api/v1/targets' | python3 -c '
import sys,json
t = json.load(sys.stdin)["data"]["activeTargets"]
assert len(t)==3,t
assert any(r["scrapeUrl"]=="https://127.0.0.2:9443/metrics/8221" and r["labels"]["instance"]=="127.0.0.2:8221" and r["health"]=="up" for r in t), t
'
query_url='https://127.0.0.1:9444/api/v1/query?query=mp_compose_probe'
test "$(curl --cacert "$testdir/test.crt" -sS -o /dev/null -w '%{http_code}' "$query_url")" = 403
curl --cacert "$testdir/test.crt" -fsS -H "Authorization: Bearer $query_token" "$query_url" | grep -q '"42"'
for svc in prometheus alertmanager feishu node-exporter; do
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

# Direct mode must trust the mounted CA independently of the proxy test override.
docker compose down
unset COMPOSE_FILE
export MP_REMOTE_TARGETS='' MP_LOCAL_PORTS='' MP_DIRECT_TARGETS='127.0.0.2=8251'
docker compose up -d
docker compose exec -T prometheus promtool check config /generated/prometheus.yml
for i in {1..35}; do
  if curl -fsS 'http://127.0.0.1:9090/api/v1/targets' | python3 -c '
import json,sys
targets = json.load(sys.stdin)["data"]["activeTargets"]
sys.exit(not any(r["scrapeUrl"]=="https://127.0.0.2:18251/metrics" and
    r["labels"]["instance"]=="127.0.0.2:8251" and r["labels"]["service"]=="analytics-service"
    and r["health"]=="up" for r in targets))'; then exit 0; fi
  sleep 2
done
exit 1
