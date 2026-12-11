# Rendered by 40-gateway.sh (envsubst) into /etc/nginx/conf.d/default.conf. Do not edit the rendered copy.
resolver 127.0.0.11 ipv6=off valid=5s;   # Docker DNS; re-resolved so `--scale ingest-api=N` load-balances
server_tokens off;

# Log everything except successful ingests: at thousands of requests/s, a line per accepted batch costs real CPU.
# Rate limiting (429), auth failures and errors are still logged.
map $status $log_request {
    ~^2     0;
    default 1;
}
access_log /dev/stdout combined if=$log_request;

# Keep-alive pool to the ingest API. `resolve` re-resolves the Docker DNS name, so scaling ingest-api still works,
# and connections are reused instead of opening a new TCP connection for every request.
upstream ingest_api {
    zone ingest_api 64k;
    server ingest-api:8082 resolve;
    keepalive 256;
}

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
