# tufpub with everything it calls, for machines without Go or keepassxc-cli.
# Built and started by scripts/docker.sh.
FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.Version=${VERSION}" -o /tufpub ./cmd/tufpub

FROM debian:trixie-slim
# keepassxc brings keepassxc-cli; its window is never started here. The rest is what
# scripts/deploy.sh of a repository needs for "tufpub deploy".
RUN apt-get update \
    && apt-get install -y --no-install-recommends keepassxc ca-certificates \
       bash openssh-client rclone jq curl findutils coreutils \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /tufpub /usr/local/bin/tufpub
ENV LANG=C.UTF-8 TERM=xterm-256color
ENTRYPOINT ["tufpub"]
