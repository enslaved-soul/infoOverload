# Rendered by 40-gateway.sh when DASHBOARD_HOST is set: serves the dashboard on the same :443 as the ingest
# gateway, chosen by hostname (SNI / Host header). The dashboard container itself stays on the internal network.
server {
    listen 8443 ssl;
    http2 on;
    server_name ${DASHBOARD_HOST};
    ssl_certificate     /etc/nginx/certs/fullchain.pem;
    ssl_certificate_key /etc/nginx/certs/privkey.pem;
    ssl_protocols TLSv1.2 TLSv1.3;
    ssl_session_cache shared:SSL:10m;
    ssl_session_timeout 1d;
    ssl_session_tickets off;
    add_header Strict-Transport-Security "max-age=31536000" always;
    add_header X-Content-Type-Options "nosniff" always;
    add_header Referrer-Policy "strict-origin-when-cross-origin" always;

    # Importing history: large uploads that take minutes (the dashboard container applies the same limits).
    location ~ ^/api/v1/admin/projects/[^/]+/import$ {
        client_max_body_size 200m;
        proxy_request_buffering off;
        resolver 127.0.0.11 ipv6=off valid=5s;
        set $dashboard http://dashboard:80;
        proxy_pass $dashboard;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_set_header X-Forwarded-Proto https;
        proxy_hide_header X-Content-Type-Options;
        proxy_hide_header Referrer-Policy;
        proxy_read_timeout 900s;
        proxy_send_timeout 900s;
    }

    # Answers to questions stream as server-sent events: pass each one on as it comes.
    location = /api/v1/ai/ask {
        resolver 127.0.0.11 ipv6=off valid=5s;
        set $dashboard http://dashboard:80;
        proxy_pass $dashboard;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_set_header X-Forwarded-Proto https;
        proxy_hide_header X-Content-Type-Options;
        proxy_hide_header Referrer-Policy;
        proxy_buffering off;
        proxy_read_timeout 300s;
    }

    location / {
        resolver 127.0.0.11 ipv6=off valid=5s;
        set $dashboard http://dashboard:80;
        proxy_pass $dashboard;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        # Overwrite, never append: the dashboard's rate limits trust this header, so a client must not be able to forge it.
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_set_header X-Forwarded-Proto https;
        # The dashboard container sends these too (for installs without the gateway); keep one copy, this server's.
        proxy_hide_header X-Content-Type-Options;
        proxy_hide_header Referrer-Policy;
        proxy_read_timeout 120s;
    }
}
