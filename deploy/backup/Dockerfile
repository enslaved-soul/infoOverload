# Backups of ClickHouse and Postgres (see backup.sh). pg_dump matches the bundled Postgres 17; it also dumps
# older servers (hosted Postgres 13+).
FROM postgres:17-alpine
RUN apk add --no-cache curl jq rclone
COPY backup.sh /usr/local/bin/backup
ENTRYPOINT ["/usr/local/bin/backup"]
CMD ["run"]
