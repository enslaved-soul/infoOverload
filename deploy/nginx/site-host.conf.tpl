# Rendered by 40-gateway.sh when SITE_HOST is set: the product page on the bare domain, and www redirecting to it.
server {
    listen 8443 ssl;
    http2 on;
    server_name ${SITE_HOST};
    ssl_certificate     /etc/nginx/certs/fullchain.pem;
    ssl_certificate_key /etc/nginx/certs/privkey.pem;
    ssl_protocols TLSv1.2 TLSv1.3;
    add_header Strict-Transport-Security "max-age=31536000" always;
    add_header X-Content-Type-Options "nosniff" always;
    add_header Referrer-Policy "strict-origin-when-cross-origin" always;
    add_header Content-Security-Policy "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'" always;

    root /usr/share/nginx/site;
    index index.html;
    error_page 404 /404.html;
    location / {
        try_files $uri $uri/ =404;
        # `expires`, not add_header: an add_header here would silently drop every add_header above.
        expires 5m;
    }
}

server {
    listen 8443 ssl;
    http2 on;
    server_name www.${SITE_HOST};
    ssl_certificate     /etc/nginx/certs/fullchain.pem;
    ssl_certificate_key /etc/nginx/certs/privkey.pem;
    return 301 https://${SITE_HOST}$request_uri;
}
