ARG VERSION=dev
FROM golang:1.27-alpine AS build
ARG VERSION
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go generate ./internal/kopia && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/hikae ./cmd/hikae

FROM alpine:3.22
ARG VERSION=dev
RUN apk add --no-cache ca-certificates postgresql-client su-exec \
    && install -d -o 70 -g 70 -m 0700 /var/lib/hikae /run/hikae-secrets
COPY --from=build /out/hikae /usr/local/bin/hikae
COPY examples/entrypoint.sh /usr/local/bin/hikae-entrypoint
RUN chmod 0755 /usr/local/bin/hikae /usr/local/bin/hikae-entrypoint
ENV HOME=/var/lib/hikae
HEALTHCHECK --interval=1m --timeout=10s --retries=3 CMD su-exec 70:70 /usr/local/bin/hikae status --config /etc/hikae/config.yaml --state-dir /var/lib/hikae
ENTRYPOINT ["/usr/local/bin/hikae-entrypoint"]
CMD ["daemon", "--config", "/etc/hikae/config.yaml", "--state-dir", "/var/lib/hikae"]
