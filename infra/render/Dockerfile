FROM golang:1.26.6-alpine AS api
WORKDIR /build
RUN apk add --no-cache build-base ca-certificates
COPY services/api/go.mod services/api/go.sum ./
RUN go mod download
COPY services/api/ ./
RUN CGO_ENABLED=1 go build -trimpath -ldflags="-w -s" -o /airtalk ./cmd/server

FROM node:22-alpine AS web
WORKDIR /build
COPY package.json package-lock.json ./
COPY apps/web/package.json apps/web/
COPY packages/types/package.json packages/types/
RUN npm ci
COPY . .
ARG APP_ORIGIN
ENV APP_ORIGIN=${APP_ORIGIN}
ENV NEXT_TELEMETRY_DISABLED=1
ENV NEXT_PUBLIC_USE_SAME_ORIGIN=true
RUN npm run build -w @luratalk/web

FROM caddy:2-alpine AS caddy

FROM node:22-alpine
RUN apk add --no-cache bash ca-certificates su-exec tini tzdata \
    && addgroup -S app && adduser -S -G app app \
    && mkdir -p /srv/api/data/uploads && chown -R app:app /srv/api
COPY --from=api /airtalk /usr/local/bin/airtalk
COPY --from=web /build/apps/web/.next/standalone /srv/web
COPY --from=web /build/apps/web/.next/static /srv/web/apps/web/.next/static
COPY --from=web /build/apps/web/public /srv/web/apps/web/public
COPY --from=caddy /usr/bin/caddy /usr/local/bin/caddy
COPY infra/render/Caddyfile /etc/airtalk/Caddyfile
COPY infra/render/start.sh /usr/local/bin/airtalk-start
RUN chmod +x /usr/local/bin/airtalk-start
ENV NODE_ENV=production NEXT_TELEMETRY_DISABLED=1 PORT=10000
EXPOSE 10000
ENTRYPOINT ["/sbin/tini", "--", "/usr/local/bin/airtalk-start"]
