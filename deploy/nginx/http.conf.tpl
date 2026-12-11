# Plain HTTP (port 80 on the host): answer Let's Encrypt challenges for certificate renewal, send everything else to HTTPS.
server {
    listen 8080 default_server;
    location /.well-known/acme-challenge/ {
        root /var/www/acme;
        default_type text/plain;
    }
    location / {
        return 301 https://$host$request_uri;
    }
}
