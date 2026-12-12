#!/bin/bash
# One-shot setup of the production stack on a fresh Ubuntu 22.04/24.04 VM (EC2, Hetzner, ...).
#
#   git clone https://github.com/enslaved-soul/infoOverload.git && cd infoOverload
#   sudo DASHBOARD_DOMAIN=app.example.com SITE_DOMAIN=example.com ./deploy/vm-setup.sh analytics.example.com you@example.com
#
# analytics.example.com is the ingest endpoint the SDKs send to; DASHBOARD_DOMAIN is where people open the dashboard;
# SITE_DOMAIN (optional) serves the product page in site/, with www.SITE_DOMAIN redirecting to it.
# All are served on :443 and share one certificate; port 80 redirects to HTTPS and answers certificate renewals.
# Before running: every DNS record must already point at this VM's public IP, and ports 80 and 443 must be open in
# the cloud firewall / security group.
# Safe to re-run: every step is skipped when it is already done.
set -euo pipefail

DOMAIN="${1:-}"
EMAIL="${2:-}"
if [ -z "$DOMAIN" ]; then
  echo "usage: sudo DASHBOARD_DOMAIN=<dashboard-host> $0 <ingest-domain> [letsencrypt-email]" >&2
  exit 1
fi
if [ "$(id -u)" -ne 0 ]; then
  echo "run with sudo" >&2
  exit 1
fi

DASH="${DASHBOARD_DOMAIN:-}"
if [ -z "$DASH" ]; then
  echo "set DASHBOARD_DOMAIN=<hostname for the dashboard>, e.g. sudo DASHBOARD_DOMAIN=app.example.com $0 $DOMAIN" >&2
  exit 1
fi

SITE="${SITE_DOMAIN:-}"
NAMES=("$DOMAIN" "$DASH")
if [ -n "$SITE" ]; then NAMES+=("$SITE" "www.$SITE"); fi

REPO="$(cd "$(dirname "$0")/.." && pwd)"
RUN_USER="${SUDO_USER:-root}"
COMPOSE="docker compose --env-file $REPO/.env.prod -f $REPO/docker-compose.prod.yml"
cd "$REPO"

step() { printf '\n==> %s\n' "$*"; }

# ---------------------------------------------------------------- DNS must point here, or certbot will fail
step "Checking DNS for ${NAMES[*]}"
public_ip="$(curl -fsS --max-time 10 https://checkip.amazonaws.com | tr -d '[:space:]')"
for name in "${NAMES[@]}"; do
  dns_ip="$(getent ahostsv4 "$name" | awk 'NR==1{print $1}')"
  echo "this machine: ${public_ip:-unknown}   $name resolves to: ${dns_ip:-nothing}"
  if [ -z "$dns_ip" ] || [ "$dns_ip" != "$public_ip" ]; then
    echo "DNS for $name does not point at this machine yet. Add an A record -> $public_ip, wait a few minutes, re-run." >&2
    exit 1
  fi
done

# ---------------------------------------------------------------- Docker
step "Docker"
if ! command -v docker >/dev/null 2>&1; then
  curl -fsSL https://get.docker.com | sh
fi
systemctl enable --now docker
if [ "$RUN_USER" != "root" ]; then usermod -aG docker "$RUN_USER"; fi

# ---------------------------------------------------------------- Swap: a safety net on 4 GB machines
step "Swap"
if ! swapon --show | grep -q .; then
  fallocate -l 2G /swapfile
  chmod 600 /swapfile
  mkswap /swapfile >/dev/null
  swapon /swapfile
  grep -q '^/swapfile' /etc/fstab || echo '/swapfile none swap sw 0 0' >> /etc/fstab
  echo "added 2 GB swap"
else
  echo "swap already present"
fi

# ---------------------------------------------------------------- Config and secrets
# Before the certificate: certbot runs an existing renewal hook when it expands a certificate, and that hook needs
# a complete .env.prod (DASHBOARD_HOST included).
step "Environment"
if [ ! -f "$REPO/.env.prod" ]; then
  "$REPO/deploy/gen-env.sh"
else
  echo ".env.prod already exists, keeping it"
fi
# (Re)apply the hostnames, also on an existing file.
set_env() { if grep -q "^$1=" "$REPO/.env.prod"; then sed -i "s|^$1=.*|$1=$2|" "$REPO/.env.prod"; else echo "$1=$2" >> "$REPO/.env.prod"; fi; }
set_env DASHBOARD_HOST "$DASH"
set_env SITE_HOST "$SITE"
set_env QUERY_CORS_ORIGINS "https://$DASH"
# Files written before Postgres was added have no POSTGRES_PASSWORD yet.
if ! grep -q '^POSTGRES_PASSWORD=.' "$REPO/.env.prod"; then set_env POSTGRES_PASSWORD "$(openssl rand -hex 16)"; fi
if [ "$RUN_USER" != "root" ]; then chown "$RUN_USER":"$RUN_USER" "$REPO/.env.prod"; fi

# ---------------------------------------------------------------- Certificate (Let's Encrypt, HTTP-01 on port 80)
step "TLS certificate"
if ! command -v certbot >/dev/null 2>&1; then
  apt-get update -qq
  DEBIAN_FRONTEND=noninteractive apt-get install -y -qq certbot
fi
# One certificate for every hostname; re-issued (expanded) when a name is missing from the existing one.
ACME_DIR="$REPO/deploy/acme"
mkdir -p "$ACME_DIR"
need_cert=0
if [ ! -d "/etc/letsencrypt/live/$DOMAIN" ]; then
  need_cert=1
else
  sans="$(openssl x509 -in "/etc/letsencrypt/live/$DOMAIN/fullchain.pem" -noout -ext subjectAltName 2>/dev/null)"
  for name in "${NAMES[@]}"; do echo "$sans" | grep -q "DNS:$name\b" || need_cert=1; done
fi
if [ "$need_cert" = 1 ]; then
  if [ -n "$EMAIL" ]; then contact=(--email "$EMAIL"); else contact=(--register-unsafely-without-email); fi
  domains=(); for name in "${NAMES[@]}"; do domains+=(-d "$name"); done
  # If the gateway already owns port 80 it answers the challenge (webroot); on a fresh machine certbot listens itself.
  if ss -ltn '( sport = :80 )' | grep -q LISTEN; then auth=(--webroot -w "$ACME_DIR"); else auth=(--standalone); fi
  certbot certonly "${auth[@]}" --non-interactive --agree-tos "${contact[@]}" --cert-name "$DOMAIN" --expand "${domains[@]}"
fi

mkdir -p "$REPO/deploy/certs"
install_certs() {
  cp -L "/etc/letsencrypt/live/$DOMAIN/fullchain.pem" "$REPO/deploy/certs/fullchain.pem"
  cp -L "/etc/letsencrypt/live/$DOMAIN/privkey.pem" "$REPO/deploy/certs/privkey.pem"
  chmod 600 "$REPO/deploy/certs/privkey.pem"
}
install_certs

# Renewal: certbot's own timer runs `certbot renew`; this hook copies the new files and reloads both nginx containers.
cat > /etc/letsencrypt/renewal-hooks/deploy/infooverload.sh <<HOOK
#!/bin/sh
set -e
cp -L /etc/letsencrypt/live/$DOMAIN/fullchain.pem $REPO/deploy/certs/fullchain.pem
cp -L /etc/letsencrypt/live/$DOMAIN/privkey.pem $REPO/deploy/certs/privkey.pem
chmod 600 $REPO/deploy/certs/privkey.pem
cd $REPO
$COMPOSE exec -T nginx nginx -s reload
HOOK
chmod +x /etc/letsencrypt/renewal-hooks/deploy/infooverload.sh

# ---------------------------------------------------------------- Start
step "Building and starting the stack (first build takes a few minutes)"
$COMPOSE up -d --build

# The gateway now owns port 80, so renewals must go through it (webroot) instead of certbot's own listener.
step "Certificate renewal via the gateway"
for _ in $(seq 1 30); do
  [ "$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1/)" = "301" ] && break
  sleep 1
done
conf="/etc/letsencrypt/renewal/$DOMAIN.conf"
if ! grep -q "^authenticator = webroot" "$conf"; then
  if ! certbot reconfigure --cert-name "$DOMAIN" --webroot -w "$ACME_DIR" --non-interactive >/dev/null 2>&1; then
    # Older certbot without `reconfigure`: edit the renewal config directly.
    sed -i "s|^authenticator = .*|authenticator = webroot\nwebroot_path = $ACME_DIR,|" "$conf"
    { echo "[[webroot_map]]"; for name in "${NAMES[@]}"; do echo "$name = $ACME_DIR"; done; } >> "$conf"
  fi
fi
certbot renew --dry-run --cert-name "$DOMAIN" --quiet && echo "renewal through the gateway works (dry run)"

step "Waiting for the query service"
for _ in $(seq 1 60); do
  if $COMPOSE logs query 2>/dev/null | grep -q "query API listening"; then break; fi
  sleep 2
done
sleep 5

pw="$(grep '^ADMIN_PASSWORD=' "$REPO/.env.prod" | cut -d= -f2)"
wk="$($COMPOSE logs query 2>/dev/null | grep -m1 'write key' | awk '{print $NF}' || true)"

cat <<EOF

==================================================================
Done.
  Dashboard:     https://$DASH${SITE:+
  Product page:  https://$SITE}
  Setup code:    $pw      (ADMIN_PASSWORD in $REPO/.env.prod; the dashboard asks for it to create the owner account)
  SDK endpoint:  https://$DOMAIN
  Write key:     ${wk:-<see Settings -> API keys in the dashboard>}

Check it:   curl https://$DOMAIN/healthz
Logs:       $COMPOSE logs -f
Memory:     docker stats --no-stream
Certificate renews automatically (certbot timer + hook). Test with: sudo certbot renew --dry-run
Log out and back in once so '$RUN_USER' can run docker without sudo.
==================================================================
EOF
