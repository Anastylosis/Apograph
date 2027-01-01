# syntax=docker/dockerfile:1.7

# GO_VERSION mirrors the `go` directive in go.mod; CI checks the two agree.
ARG GO_VERSION=1.26.12

FROM golang:${GO_VERSION}-alpine AS builder

ARG VERSION=dev
ARG COMMIT=unknown
ARG DATE=unknown

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build \
    -ldflags "-s -w -X main.version=${VERSION} -X main.commit=${COMMIT} -X main.date=${DATE}" \
    -o /apograph ./cmd/apograph/

FROM alpine:3.24
RUN apk add --no-cache ca-certificates tzdata
COPY --from=builder /apograph /usr/local/bin/apograph
# The publish workflow generates the second file; a build without it passes too.
COPY LICENSE THIRD_PARTY_LICENSES.tx[t] /usr/share/doc/apograph/
# The config goes in /config/apograph/config.yaml, the journal, run lock and
# reports in /state/apograph; mount both, and the SSH key the config names.
# The journal must outlive the container, or an interrupted run cannot be
# undone.
ENV XDG_CONFIG_HOME=/config XDG_STATE_HOME=/state
WORKDIR /state
ENTRYPOINT ["apograph"]
