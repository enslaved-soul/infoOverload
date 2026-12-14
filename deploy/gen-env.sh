#!/bin/sh
# Creates .env.prod from .env.prod.example with random secrets. Refuses to overwrite an existing file.
# The generated ADMIN_PASSWORD is printed once; it is also stored in .env.prod (chmod 600).
set -eu
root="$(cd "$(dirname "$0")/.." && pwd)"
src="$root/.env.prod.example"
dst="$root/.env.prod"

if [ -e "$dst" ]; then
  echo "$dst already exists; not overwriting. Delete it first to regenerate." >&2
  exit 1
fi

rand() { openssl rand -hex "$1"; }
ch="$(rand 16)"
pw="$(rand 12)"
pg="$(rand 16)"
secret="$(rand 32)"
secrets_key="$(rand 32)"

# Fill only the empty secret lines, keep everything else (and the comments) as in the example.
sed -e "s|^DASHBOARD_HOST=\$|DASHBOARD_HOST=${DASHBOARD_HOST:-}|" \
    -e "s|^CLICKHOUSE_PASSWORD=\$|CLICKHOUSE_PASSWORD=$ch|" \
    -e "s|^POSTGRES_PASSWORD=\$|POSTGRES_PASSWORD=$pg|" \
    -e "s|^ADMIN_PASSWORD=\$|ADMIN_PASSWORD=$pw|" \
    -e "s|^ADMIN_SECRET=\$|ADMIN_SECRET=$secret|" \
    -e "s|^SECRETS_KEY=\$|SECRETS_KEY=$secrets_key|" \
    "$src" > "$dst"
chmod 600 "$dst"

echo "wrote $dst"
echo "dashboard setup code (create the owner account with it): $pw"
echo "next: put fullchain.pem and privkey.pem in ${CERTS_DIR:-deploy/certs}, then"
echo "  docker compose --env-file .env.prod -f docker-compose.prod.yml up -d --build"
