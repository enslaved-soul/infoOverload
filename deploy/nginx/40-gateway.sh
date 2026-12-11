#!/bin/sh
# Runs from /docker-entrypoint.d before nginx starts: renders config from env and enables TLS if certs are mounted.
set -eu

export RATE_LIMIT_IP_RPS="${RATE_LIMIT_IP_RPS:-50}"
export RATE_LIMIT_IP_BURST="${RATE_LIMIT_IP_BURST:-100}"
export RATE_LIMIT_KEY_RPS="${RATE_LIMIT_KEY_RPS:-2000}"
export RATE_LIMIT_KEY_BURST="${RATE_LIMIT_KEY_BURST:-4000}"
VARS='${RATE_LIMIT_IP_RPS} ${RATE_LIMIT_IP_BURST} ${RATE_LIMIT_KEY_RPS} ${RATE_LIMIT_KEY_BURST}'

mkdir -p /etc/nginx/snippets

# Behind a cloud load balancer, set TRUSTED_PROXIES (comma-separated CIDRs) so limits apply to the real client IP.
: > /etc/nginx/snippets/realip.conf
if [ -n "${TRUSTED_PROXIES:-}" ]; then
  {
    echo "real_ip_header X-Forwarded-For;"
    echo "real_ip_recursive on;"
    echo "$TRUSTED_PROXIES" | tr ',' '\n' | while read -r cidr; do
      [ -n "$cidr" ] && echo "set_real_ip_from $cidr;"
    done
  } > /etc/nginx/snippets/realip.conf
fi

envsubst "$VARS" < /opt/gateway/ingest.conf.tpl  > /etc/nginx/snippets/ingest.conf
envsubst "$VARS" < /opt/gateway/gateway.conf.tpl > /etc/nginx/conf.d/default.conf

if [ -f /etc/nginx/certs/fullchain.pem ] && [ -f /etc/nginx/certs/privkey.pem ]; then
  cat >> /etc/nginx/conf.d/default.conf <<'TLS'

server {
    listen 8443 ssl default_server;
    http2 on;
    ssl_certificate     /etc/nginx/certs/fullchain.pem;
    ssl_certificate_key /etc/nginx/certs/privkey.pem;
    ssl_protocols TLSv1.2 TLSv1.3;
    ssl_session_cache shared:SSL:10m;
    ssl_session_timeout 1d;
    ssl_session_tickets off;
    add_header Strict-Transport-Security "max-age=31536000" always;
    include /etc/nginx/snippets/ingest.conf;
}
TLS
  echo "gateway: TLS enabled on :8443"
  # Port 80: certificate challenges + redirect to HTTPS (published only in the production compose file).
  cp /opt/gateway/http.conf.tpl /etc/nginx/conf.d/http.conf
  # Optional: the product page on the bare domain (and www -> bare).
  if [ -n "${SITE_HOST:-}" ]; then
    export SITE_HOST
    envsubst '${SITE_HOST}' < /opt/gateway/site-host.conf.tpl >> /etc/nginx/conf.d/default.conf
    echo "gateway: product page served for ${SITE_HOST} and www.${SITE_HOST}"
  fi
  # Optional: also serve the dashboard here, on its own hostname.
  if [ -n "${DASHBOARD_HOST:-}" ]; then
    export DASHBOARD_HOST
    envsubst '${DASHBOARD_HOST}' < /opt/gateway/dashboard-host.conf.tpl >> /etc/nginx/conf.d/default.conf
    echo "gateway: dashboard served for host ${DASHBOARD_HOST}"
  fi
elif [ "${REQUIRE_TLS:-}" = "1" ]; then
  echo "gateway: REQUIRE_TLS=1 but /etc/nginx/certs has no fullchain.pem and privkey.pem; refusing to start" >&2
  exit 1
else
  echo "gateway: no certs in /etc/nginx/certs (fullchain.pem, privkey.pem); serving plain HTTP only"
fi
echo "gateway: rate limits ip=${RATE_LIMIT_IP_RPS}r/s(burst ${RATE_LIMIT_IP_BURST}) key=${RATE_LIMIT_KEY_RPS}r/s(burst ${RATE_LIMIT_KEY_BURST})"
