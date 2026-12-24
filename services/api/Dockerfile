FROM golang:1.26.6-alpine AS builder
WORKDIR /app
RUN apk add --no-cache build-base ca-certificates
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=1 go build -trimpath -ldflags="-w -s" -o /server ./cmd/server

FROM alpine:3.22
RUN apk add --no-cache ca-certificates tzdata && addgroup -S app && adduser -S app -G app
WORKDIR /app
COPY --from=builder /server /usr/local/bin/airtak
RUN mkdir -p /app/data/uploads && chown -R app:app /app
USER app
EXPOSE 8080
CMD ["airtak"]
