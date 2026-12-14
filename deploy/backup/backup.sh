#!/bin/sh
# Backups of the two databases that matter: ClickHouse (events) and Postgres (accounts, projects, keys,
# dashboards, alerts). Kafka/Redpanda is only a buffer in front of ClickHouse and is not backed up.
#
#   backup run              wait for BACKUP_HOUR (UTC) every day and back up; the container's default
#   backup now              back up once, right away
#   backup list             list the backups there are
#   backup restore NAME     restore one (NAME from `list`, or "latest"); needs --yes, see below
#
# Where they go:
#   - BACKUP_S3_BUCKET set: an S3-compatible bucket (AWS S3, Cloudflare R2, Backblaze B2, MinIO, ...). ClickHouse
#     uploads its backup itself; the Postgres dump is uploaded with rclone. Required on a cluster.
#   - otherwise: /backups, a folder on this machine (BACKUP_DIR in compose). That protects against mistakes
#     (a bad deletion, a broken upgrade) but not against losing the machine: copy it elsewhere, or use S3.
#
# ClickHouse backups are incremental: a full one every BACKUP_FULL_EVERY_DAYS days, and each day in between
# stores only what changed since that full one. A full backup and its incrementals form a chain; chains whose
# newest backup is older than BACKUP_KEEP_DAYS are deleted, never the newest chain.
#
# The outcome of every run is recorded in Postgres (settings key backup_status) and shown in the Control panel.
set -eu

: "${CLICKHOUSE_HTTP:=http://clickhouse:8123}" # comma-separated; the first that answers is used
: "${CLICKHOUSE_DB:=default}"
: "${CLICKHOUSE_USER:=default}"
: "${CLICKHOUSE_PASSWORD:?CLICKHOUSE_PASSWORD is required}"
: "${POSTGRES_URL:?POSTGRES_URL is required}"
: "${BACKUP_HOUR:=3}"
: "${BACKUP_KEEP_DAYS:=14}"
: "${BACKUP_FULL_EVERY_DAYS:=7}"
: "${BACKUP_S3_ENDPOINT:=https://s3.amazonaws.com}"
: "${BACKUP_S3_BUCKET:=}"
: "${BACKUP_S3_PREFIX:=infooverload}"
: "${BACKUP_S3_REGION:=us-east-1}"
: "${BACKUP_S3_ACCESS_KEY:=}"
: "${BACKUP_S3_SECRET_KEY:=}"
: "${CLICKHOUSE_CLUSTER:=}"
LOCAL=/backups

log() { echo "$(date -u +%Y-%m-%dT%H:%M:%SZ) backup: $*" >&2; }
die() { log "$*"; exit 1; }

case "$BACKUP_HOUR$BACKUP_KEEP_DAYS$BACKUP_FULL_EVERY_DAYS" in *[!0-9]*) die "BACKUP_HOUR, BACKUP_KEEP_DAYS and BACKUP_FULL_EVERY_DAYS must be whole numbers" ;; esac
case "$CLICKHOUSE_DB" in *[!A-Za-z0-9_]*) die "CLICKHOUSE_DB may only contain letters, digits and underscores" ;; esac
[ -n "$BACKUP_S3_BUCKET" ] || [ -z "$CLICKHOUSE_CLUSTER" ] || die "on a cluster, backups need an S3 bucket (BACKUP_S3_BUCKET): a local folder is on one server only"

if [ -n "$BACKUP_S3_BUCKET" ]; then
	[ -n "$BACKUP_S3_ACCESS_KEY" ] && [ -n "$BACKUP_S3_SECRET_KEY" ] || die "BACKUP_S3_BUCKET needs BACKUP_S3_ACCESS_KEY and BACKUP_S3_SECRET_KEY"
	DEST=s3
	S3_BASE="${BACKUP_S3_ENDPOINT%/}/$BACKUP_S3_BUCKET${BACKUP_S3_PREFIX:+/${BACKUP_S3_PREFIX%/}}"
	REMOTE=":s3:$BACKUP_S3_BUCKET${BACKUP_S3_PREFIX:+/${BACKUP_S3_PREFIX%/}}"
	export RCLONE_S3_PROVIDER=Other RCLONE_S3_ENDPOINT="$BACKUP_S3_ENDPOINT" RCLONE_S3_REGION="$BACKUP_S3_REGION" \
		RCLONE_S3_ACCESS_KEY_ID="$BACKUP_S3_ACCESS_KEY" RCLONE_S3_SECRET_ACCESS_KEY="$BACKUP_S3_SECRET_KEY" \
		RCLONE_S3_FORCE_PATH_STYLE=true RCLONE_S3_NO_CHECK_BUCKET=true
else
	DEST=local
	mkdir -p "$LOCAL/clickhouse" "$LOCAL/postgres"
	chown 101:101 "$LOCAL/clickhouse" 2>/dev/null || true # the ClickHouse server writes there as its own user
fi

sqlq() { printf '%s' "$1" | sed "s/\\\\/\\\\\\\\/g; s/'/\\\\'/g"; } # escape for a ClickHouse string literal

# ch SQL: runs a query on the ClickHouse server chosen by pick_ch and prints the result.
CH=""
pick_ch() {
	for u in $(echo "$CLICKHOUSE_HTTP" | tr ',' ' '); do
		if printf 'SELECT 1' | chq "$u" >/dev/null 2>&1; then CH=$u; return 0; fi
	done
	return 1
}
chq() { curl -sS --fail-with-body -H "X-ClickHouse-User: $CLICKHOUSE_USER" -H "X-ClickHouse-Key: $CLICKHOUSE_PASSWORD" --data-binary @- "$1/?database=$CLICKHOUSE_DB"; }
ch() { printf '%s' "$1" | chq "$CH"; }

# target CHAIN NAME: the BACKUP/RESTORE destination clause for one ClickHouse backup.
target() {
	if [ "$DEST" = s3 ]; then
		printf "S3('%s/clickhouse/%s/%s', '%s', '%s')" "$(sqlq "$S3_BASE")" "$1" "$2" "$(sqlq "$BACKUP_S3_ACCESS_KEY")" "$(sqlq "$BACKUP_S3_SECRET_KEY")"
	else
		printf "Disk('backups', 'clickhouse/%s/%s')" "$1" "$2"
	fi
}

# Listing: chains (one per full backup), and the backups in a chain, oldest first. Names are UTC timestamps.
chains() {
	if [ "$DEST" = s3 ]; then rclone lsf --dirs-only "$REMOTE/clickhouse/" 2>/dev/null | tr -d / | sort
	else ls -1 "$LOCAL/clickhouse" 2>/dev/null | sort; fi
}
members() { # the full backup first, then the incrementals by time
	if [ "$DEST" = s3 ]; then m=$(rclone lsf --dirs-only "$REMOTE/clickhouse/$1/" 2>/dev/null | tr -d / | sort)
	else m=$(ls -1 "$LOCAL/clickhouse/$1" 2>/dev/null | sort); fi
	printf '%s\n' "$m" | grep -x full || true
	printf '%s\n' "$m" | grep -vx -e full -e '' || true
}
stamp_epoch() { date -u -D '%Y%m%dT%H%M%SZ' -d "$1" +%s 2>/dev/null || echo 0; }

record() { # record OK NAME KIND ERROR: the outcome, for the Control panel
	json=$(jq -nc --argjson ok "$1" --arg name "$2" --arg kind "$3" --arg err "$4" --arg dest "$DEST" \
		--arg at "$(date -u +%Y-%m-%dT%H:%M:%SZ)" --argjson keep "$BACKUP_KEEP_DAYS" \
		'{ok: $ok, at: $at, name: $name, kind: $kind, error: $err, destination: $dest, keep_days: $keep}')
	# The previous successful run is kept next to a failure, so the panel can say how old the last good backup is.
	printf '%s' "INSERT INTO settings (key, value, updated_at, updated_by) VALUES ('backup_status',
		CASE WHEN (:'v'::jsonb->>'ok')::boolean THEN :'v'::jsonb || jsonb_build_object('last_ok_at', :'v'::jsonb->'at')
		     ELSE :'v'::jsonb || jsonb_build_object('last_ok_at', (SELECT value->'last_ok_at' FROM settings WHERE key = 'backup_status')) END,
		now(), 'backup')
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now(), updated_by = 'backup';" |
		psql -q -X -v ON_ERROR_STOP=1 -v v="$json" "$POSTGRES_URL" >/dev/null 2>&1 || log "could not record the outcome in Postgres"
}

backup_clickhouse() { # backup_clickhouse STAMP: prints "chain/name kind"
	stamp=$1
	chain=$(chains | tail -n 1)
	kind=incremental
	if [ -z "$chain" ] || [ $(( $(date -u +%s) - $(stamp_epoch "$chain") )) -ge $(( BACKUP_FULL_EVERY_DAYS * 86400 - 3600 )) ]; then
		chain=$stamp kind=full
	fi
	name=$stamp
	[ "$kind" = full ] && name=full
	base=""
	[ "$kind" = incremental ] && base=" base_backup = $(target "$chain" full),"

	if [ "$DEST" = local ]; then # don't fill the disk ClickHouse itself needs
		need=$(ch "SELECT toUInt64(sum(bytes_on_disk)) FROM system.parts WHERE active AND database = currentDatabase()")
		[ "$kind" = incremental ] && need=$(( need / 5 ))
		free=$(( $(df -Pk "$LOCAL" | awk 'NR==2 {print $4}') * 1024 ))
		[ "$free" -gt $(( need + 1073741824 )) ] || { echo "not enough free disk in $LOCAL for a $kind backup: about $(( need >> 20 )) MB needed plus 1 GB to spare, $(( free >> 20 )) MB free"; return 1; }
	fi

	res=$(ch "BACKUP DATABASE $CLICKHOUSE_DB TO $(target "$chain" "$name") SETTINGS${base} compression_method = 'zstd' ASYNC FORMAT TSV") || { echo "ClickHouse: $(echo "$res" | head -c 600)"; return 1; }
	id=$(echo "$res" | cut -f1)
	while :; do
		st=$(ch "SELECT status, error FROM system.backups WHERE id = '$(sqlq "$id")' FORMAT TSV") || { echo "$st"; return 1; }
		case "$st" in
			BACKUP_CREATED*) break ;;
			CREATING_BACKUP*|"") sleep 5 ;;
			*) echo "ClickHouse: $(echo "$st" | cut -f2- | head -c 600)"; return 1 ;;
		esac
	done
	echo "$chain/$name $kind"
}

backup_postgres() { # backup_postgres STAMP
	tmp=$(mktemp /tmp/pg.XXXXXX)
	if ! pg_dump --format=custom --no-owner --no-privileges "$POSTGRES_URL" >"$tmp" 2>/tmp/pg.err; then
		rm -f "$tmp"; echo "pg_dump: $(head -c 600 /tmp/pg.err)"; return 1
	fi
	if [ "$DEST" = s3 ]; then
		rclone copyto --s3-no-check-bucket "$tmp" "$REMOTE/postgres/$1.dump" 2>/tmp/pg.err || { rm -f "$tmp"; echo "uploading the Postgres dump: $(head -c 600 /tmp/pg.err)"; return 1; }
		rm -f "$tmp"
	else
		mv "$tmp" "$LOCAL/postgres/$1.dump"
	fi
}

prune() {
	newest=$(chains | tail -n 1)
	cutoff=$(( $(date -u +%s) - BACKUP_KEEP_DAYS * 86400 ))
	for c in $(chains); do
		[ "$c" = "$newest" ] && continue
		last=$(members "$c" | grep -v '^full$' | tail -n 1)
		[ -n "$last" ] || last=$c
		if [ "$(stamp_epoch "$last")" -lt "$cutoff" ]; then
			log "deleting backup chain $c (newest backup in it: $last)"
			if [ "$DEST" = s3 ]; then rclone purge "$REMOTE/clickhouse/$c" || log "could not delete chain $c"
			else rm -rf "${LOCAL:?}/clickhouse/$c"; fi
		fi
	done
	if [ "$DEST" = s3 ]; then rclone delete --min-age "${BACKUP_KEEP_DAYS}d" "$REMOTE/postgres/" 2>/dev/null || true
	else find "$LOCAL/postgres" -name '*.dump' -mtime +"$BACKUP_KEEP_DAYS" -delete; fi
}

backup_once() {
	if ! pick_ch; then
		log "FAILED: no ClickHouse server answers at $CLICKHOUSE_HTTP"; record false "" "" "no ClickHouse server answers at $CLICKHOUSE_HTTP"; return 1
	fi
	stamp=$(date -u +%Y%m%dT%H%M%SZ)
	log "starting ($DEST)"
	if ! out=$(backup_clickhouse "$stamp"); then
		log "FAILED: $out"; record false "$stamp" "" "$out"; return 1
	fi
	name=${out% *} kind=${out#* }
	if ! err=$(backup_postgres "$stamp"); then
		log "FAILED: $err"; record false "$name" "$kind" "$err"; return 1
	fi
	prune
	record true "$name" "$kind" ""
	log "done: ClickHouse $kind backup $name, Postgres dump $stamp.dump"
}

list() {
	for c in $(chains); do
		for m in $(members "$c"); do
			s=$m; [ "$m" = full ] && s=$c
			echo "$c/$m  ($( [ "$m" = full ] && echo full || echo incremental ), $(date -u -d "@$(stamp_epoch "$s")" '+%Y-%m-%d %H:%M UTC'))"
		done
	done
}

restore() {
	[ "${2:-}" = "--yes" ] || die "restoring replaces every event in ClickHouse database $CLICKHOUSE_DB and all app data in Postgres with the backup's. Stop the worker and query services first, then run: backup restore ${1:-latest} --yes"
	pick_ch || die "no ClickHouse server answers at $CLICKHOUSE_HTTP"
	name=$1
	if [ "$name" = latest ]; then
		c=$(chains | tail -n 1); [ -n "$c" ] || die "there are no backups"
		name="$c/$(members "$c" | tail -n 1)"
	fi
	chain=${name%%/*} member=${name#*/}
	[ "$chain" != "$name" ] || die "name a backup as CHAIN/NAME, as \`backup list\` prints it"
	stamp=$member; [ "$member" = full ] && stamp=$chain

	if [ "$DEST" = s3 ]; then
		rclone copyto "$REMOTE/postgres/$stamp.dump" /tmp/restore.dump || die "no Postgres dump $stamp.dump next to this backup"
	else
		[ -f "$LOCAL/postgres/$stamp.dump" ] || die "no Postgres dump $stamp.dump next to this backup"
		cp "$LOCAL/postgres/$stamp.dump" /tmp/restore.dump
	fi

	log "restoring ClickHouse from $name"
	# The views first (they write into the tables), then the tables; the backup brings all of them back.
	for t in identities_mv person_props_mv events identities person_props; do
		ch "DROP TABLE IF EXISTS $CLICKHOUSE_DB.$t SYNC" >/dev/null
	done
	res=$(ch "RESTORE DATABASE $CLICKHOUSE_DB FROM $(target "$chain" "$member") SETTINGS allow_different_database_def = 1 ASYNC FORMAT TSV") || die "ClickHouse restore failed: $res"
	id=$(echo "$res" | cut -f1)
	while :; do
		st=$(ch "SELECT status, error FROM system.backups WHERE id = '$(sqlq "$id")' FORMAT TSV")
		case "$st" in
			RESTORED*) break ;;
			RESTORING*|"") sleep 5 ;;
			*) die "ClickHouse restore failed: $(echo "$st" | cut -f2- | head -c 600)" ;;
		esac
	done
	log "restoring Postgres from $stamp.dump"
	# The dump predates its own backup's outcome: keep the current record of backups across the restore.
	status=$(psql -X -tA -c "SELECT value FROM settings WHERE key = 'backup_status'" "$POSTGRES_URL" 2>/dev/null || true)
	pg_restore --clean --if-exists --no-owner --no-privileges --single-transaction -d "$POSTGRES_URL" /tmp/restore.dump || die "pg_restore failed"
	rm -f /tmp/restore.dump
	if [ -n "$status" ]; then
		printf '%s' "INSERT INTO settings (key, value, updated_at, updated_by) VALUES ('backup_status', :'v'::jsonb, now(), 'backup')
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value;" | psql -q -X -v v="$status" "$POSTGRES_URL" >/dev/null 2>&1 || true
	fi
	log "restored $name; start the worker and query services again"
}

case "${1:-run}" in
	now) backup_once ;;
	list) list ;;
	restore) shift; restore "${1:-latest}" "${2:-}" ;;
	run)
		log "backing up every day at $(printf %02d "$BACKUP_HOUR"):00 UTC to $DEST, keeping $BACKUP_KEEP_DAYS days"
		while :; do
			now=$(date -u +%s)
			next=$(date -u -d "$(date -u +%Y-%m-%d) $(printf %02d "$BACKUP_HOUR"):00:00" +%s)
			[ "$next" -gt "$now" ] || next=$(( next + 86400 ))
			sleep $(( next - now ))
			backup_once || true
		done ;;
	*) die "usage: backup run | now | list | restore NAME --yes" ;;
esac
