# Rendered by 40-gateway.sh (envsubst) into /etc/nginx/conf.d/default.conf. Do not edit the rendered copy.
resolver 127.0.0.11 ipv6=off valid=5s;   # Docker DNS; re-resolved so `--scale ingest-api=N` load-balances
access_log /dev/stdout;
server_tokens off;

include /etc/nginx/snippets/realip.conf;

# Per-client limit, keyed on the write key (header, or ?write_key= for sendBeacon/SDK) and falling back to the IP.
map "$http_x_write_key$arg_write_key" $rl_key {
    ""      $binary_remote_addr;
    default "$http_x_write_key$arg_write_key";
}

# Two layers: a per-IP cap (stops key-guessing and floods with random keys) and a per-key cap (one noisy app can't starve the rest).
limit_req_zone $binary_remote_addr zone=ingest_ip:10m  rate=${RATE_LIMIT_IP_RPS}r/s;
limit_req_zone $rl_key             zone=ingest_key:10m rate=${RATE_LIMIT_KEY_RPS}r/s;
limit_req_status 429;
limit_req_log_level warn;

server {
    listen 8082;
    include /etc/nginx/snippets/ingest.conf;
}
