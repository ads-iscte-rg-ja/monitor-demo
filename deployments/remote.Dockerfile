# monitor-remote in a container, for the demo only: the remote is an agent
# installed on each host, not a container service. Build context: the
# monitor-remote repository next to this one (compose.yaml).
ARG GO_IMAGE=golang:1.27.4-alpine
FROM ${GO_IMAGE} AS build
# go-sqlite3 needs CGO.
RUN apk add --no-cache gcc musl-dev
WORKDIR /src
ENV CGO_ENABLED=1 GOWORK=off
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go build -trimpath -o /out/agent ./cmd/agent

FROM alpine:3.23
RUN apk add --no-cache ca-certificates && mkdir /data && chown 65532:65532 /data
COPY --from=build /out/agent /app/agent
USER 65532:65532
WORKDIR /data
ENTRYPOINT ["/app/agent"]
