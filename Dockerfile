ARG GO_VERSION=1.26
FROM golang:${GO_VERSION}-bookworm AS builder

WORKDIR /usr/src/app
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY . .

RUN go build ./src/cmd/main.go

FROM debian:bookworm

# Calendar calls need trusted HTTPS roots and current IANA time zone rules.
RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends ca-certificates tzdata \
    && rm -rf /var/lib/apt/lists/*

COPY --from=builder /usr/src/app/main /usr/local/bin/
COPY --from=builder /usr/src/app/src/migrations /usr/src/app/migrations

ENV ENV=PROD

CMD ["main"]
