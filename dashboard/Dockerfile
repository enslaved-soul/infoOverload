FROM node:22-alpine AS build
WORKDIR /app
COPY package.json package-lock.json ./
RUN npm ci
COPY . .
RUN npm run build

FROM nginx:1.27-alpine
RUN mkdir -p /etc/nginx/snippets
COPY nginx/default.conf /etc/nginx/conf.d/default.conf
COPY nginx/dashboard.conf /etc/nginx/snippets/dashboard.conf
COPY nginx/40-tls.sh /docker-entrypoint.d/40-tls.sh
RUN chmod +x /docker-entrypoint.d/40-tls.sh
COPY --from=build /app/dist /usr/share/nginx/html
EXPOSE 80 443
