#!/bin/sh
# Creates a self-signed certificate for local TLS testing in deploy/certs (browsers will warn; use curl -k).
# In production, put your real fullchain.pem and privkey.pem there instead (e.g. from Let's Encrypt).
set -eu
dir="$(cd "$(dirname "$0")" && pwd)/certs"
mkdir -p "$dir"
openssl req -x509 -newkey rsa:2048 -nodes -days 365 -subj "/CN=localhost" \
  -addext "subjectAltName=DNS:localhost,IP:127.0.0.1" \
  -keyout "$dir/privkey.pem" -out "$dir/fullchain.pem"
chmod 600 "$dir/privkey.pem"
echo "wrote $dir/fullchain.pem and $dir/privkey.pem"
