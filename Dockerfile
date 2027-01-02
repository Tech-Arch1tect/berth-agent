FROM --platform=$BUILDPLATFORM alpine:3 AS builder

COPY --from=golang:1.27-alpine /usr/local/go /usr/local/go
ENV PATH="/usr/local/go/bin:${PATH}"

WORKDIR /app

COPY go.mod go.sum ./
RUN go env -w GOTOOLCHAIN="go$(awk '$1 == "go" { print $2 }' go.mod)"
RUN go mod download

COPY . .

ARG TARGETARCH

RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} go build \
    -ldflags='-w -s -extldflags "-static"' \
    -o berth-agent \
    .

FROM docker.io/techarchitect/berth-agent-base:latest

COPY --from=docker.io/restic/restic:0.19.1 /usr/bin/restic /usr/bin/restic

RUN chmod +x /usr/bin/docker-compose

COPY --from=builder /app/berth-agent ./berth-agent

EXPOSE 8080