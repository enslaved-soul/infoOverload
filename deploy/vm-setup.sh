#!/bin/bash
# One-shot setup of the production stack on a fresh Ubuntu 22.04/24.04 VM (EC2, Hetzner, ...).
#
#   git clone https://github.com/enslaved-soul/infoOverload.git && cd infoOverload
#   sudo ./deploy/vm-setup.sh analytics.example.com you@example.com
#
# Before running: the domain's DNS A record must already point at this VM's public IP, and ports 80, 443 and
# 3443 must be open in the cloud firewall / security group (80 is only used to issue and renew the certificate).
# Safe to re-run: every step is skipped when it is already done.
set -euo pipefail

DOMAIN="${1:-}"
EMAIL="${2:-}"
if [ -z "$DOMAIN" ]; then
  echo "usage: sudo $0 <domain> [letsencrypt-email]" >&2
  exit 1
fi
if [ "$(id -u)" -ne 0 ]; then
  echo "run with sudo" >&2
  exit 1
fi

REPO="$(cd "$(dirname "$0")/.." && pwd)"
RUN_USER="${SUDO_USER:-root}"
COMPOSE="docker compose --env-file $REPO/.env.prod -f $REPO/docker-compose.prod.yml"
cd "$REPO"

step() { printf '\n==> %s\n' "$*"; }

# ---------------------------------------------------------------- DNS must point here, or certbot will fail
step "Checking DNS for $DOMAIN"
public_ip="$(curl -fsS --max-time 10 https://checkip.amazonaws.com | tr -d '[:space:]')"
dns_ip="$(getent ahostsv4 "$DOMAIN" | awk 'NR==1{print $1}')"
echo "this machine: ${public_ip:-unknown}   $DOMAIN resolves to: ${dns_ip:-nothing}"
if [ -z "$dns_ip" ] || [ "$dns_ip" != "$public_ip" ]; then
  echo "DNS for $DOMAIN does not point at this machine yet. Add an A record -> $public_ip, wait a few minutes, re-run." >&2
  exit 1
fi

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

# ---------------------------------------------------------------- Certificate (Let's Encrypt, HTTP-01 on port 80)
step "TLS certificate"
if ! command -v certbot >/dev/null 2>&1; then
  apt-get update -qq
  DEBIAN_FRONTEND=noninteractive apt-get install -y -qq certbot
fi
if [ ! -d "/etc/letsencrypt/live/$DOMAIN" ]; then
  if [ -n "$EMAIL" ]; then contact=(--email "$EMAIL"); else contact=(--register-unsafely-without-email); fi
  certbot certonly --standalone --non-interactive --agree-tos "${contact[@]}" -d "$DOMAIN"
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
$COMPOSE exec -T dashboard nginx -s reload
HOOK
chmod +x /etc/letsencrypt/renewal-hooks/deploy/infooverload.sh

# ---------------------------------------------------------------- Config and secrets
step "Environment"
if [ ! -f "$REPO/.env.prod" ]; then
  "$REPO/deploy/gen-env.sh"
  sed -i "s|^QUERY_CORS_ORIGINS=.*|QUERY_CORS_ORIGINS=https://$DOMAIN:3443|" "$REPO/.env.prod"
else
  echo ".env.prod already exists, keeping it"
fi
if [ "$RUN_USER" != "root" ]; then chown "$RUN_USER":"$RUN_USER" "$REPO/.env.prod"; fi

# ---------------------------------------------------------------- Start
step "Building and starting the stack (first build takes a few minutes)"
$COMPOSE up -d --build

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
  Dashboard:     https://$DOMAIN:3443
  Admin password: $pw      (also in $REPO/.env.prod)
  SDK endpoint:  https://$DOMAIN
  Write key:     ${wk:-<see Settings -> API keys in the dashboard>}

Check it:   curl https://$DOMAIN/healthz
Logs:       $COMPOSE logs -f
Memory:     docker stats --no-stream
Certificate renews automatically (certbot timer + hook). Test with: sudo certbot renew --dry-run
Log out and back in once so '$RUN_USER' can run docker without sudo.
==================================================================
EOF
