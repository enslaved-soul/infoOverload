#!/bin/sh
# Enables HTTPS on :443 when certs are mounted at /etc/nginx/certs (fullchain.pem, privkey.pem).
set -eu
if [ -f /etc/nginx/certs/fullchain.pem ] && [ -f /etc/nginx/certs/privkey.pem ]; then
  cat >> /etc/nginx/conf.d/default.conf <<'TLS'

server {
    listen 443 ssl;
    http2 on;
    ssl_certificate     /etc/nginx/certs/fullchain.pem;
    ssl_certificate_key /etc/nginx/certs/privkey.pem;
    ssl_protocols TLSv1.2 TLSv1.3;
    ssl_session_cache shared:SSL:10m;
    ssl_session_tickets off;
    add_header Strict-Transport-Security "max-age=31536000" always;
    include /etc/nginx/snippets/dashboard.conf;
}
TLS
  echo "dashboard: TLS enabled on :443"
elif [ "${REQUIRE_TLS:-}" = "1" ]; then
  echo "dashboard: REQUIRE_TLS=1 but /etc/nginx/certs has no fullchain.pem and privkey.pem; refusing to start" >&2
  exit 1
fi
