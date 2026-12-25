#!/usr/bin/env bash
# Run on each host. Copy only host.crt after checking its fingerprint.
set -euo pipefail
ip=${1:?usage: bash private-cert.sh PRIVATE_IPV4 [directory]}
dir=${2:-/etc/middle-platform/metrics}
[[ "$ip" =~ ^(10\.|192\.168\.|172\.(1[6-9]|2[0-9]|3[01])\.|127\.)[0-9.]+$ ]] || exit 2
umask 077
mkdir -p "$dir"
cd "$dir"
if [[ -e host.key || -e host.crt ]]; then
    echo "Certificate already exists. Use a separate directory for rotation." >&2
    exit 1
fi
# Compatible with OpenSSL 1.0.2 (no -addext).
openssl req -x509 -nodes -newkey rsa:3072 -sha256 -days 365 \
    -keyout host.key -out host.crt -config <(cat <<EOF
[req]
prompt = no
distinguished_name = dn
x509_extensions = leaf
[dn]
CN = $ip
[leaf]
subjectAltName = IP:$ip
basicConstraints = critical,CA:FALSE
keyUsage = critical,digitalSignature,keyEncipherment
extendedKeyUsage = serverAuth
EOF
)
openssl x509 -in host.crt -noout -fingerprint -sha256 -enddate
