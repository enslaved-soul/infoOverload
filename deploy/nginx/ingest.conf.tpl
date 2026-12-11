client_max_body_size 1m;

limit_req zone=ingest_ip  burst=${RATE_LIMIT_IP_BURST}  nodelay;
limit_req zone=ingest_key burst=${RATE_LIMIT_KEY_BURST} nodelay;

# The SDK treats 429 as "retry with backoff" (same event_ids, so retries are deduplicated downstream).
error_page 429 = @rate_limited;
location @rate_limited {
    add_header Access-Control-Allow-Origin "*" always;   # so browsers can read the status instead of a CORS error
    add_header Retry-After 1 always;
    default_type text/plain;
    return 429 "rate limit exceeded\n";
}

location / {
    proxy_http_version 1.1;
    proxy_set_header Connection "";   # keep the upstream connection open for reuse
    proxy_set_header Host $host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header X-Write-Key $http_x_write_key;
    proxy_pass http://ingest_api;
}
