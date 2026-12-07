# The demo app. The SDK talks to the remote over a Unix socket and needs no CGO.
ARG GO_IMAGE=golang:1.27.4-alpine
FROM ${GO_IMAGE} AS build
ENV CGO_ENABLED=0 GOWORK=off
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go build -trimpath -o /out/monitor-demo .

FROM alpine:3.23
COPY --from=build /out/monitor-demo /app/monitor-demo
# A volume mounted here first takes this folder's owner: the remote's user.
RUN mkdir /data && chown 65532:65532 /data
# The remote's user: its socket (0660) and crash folder belong to it.
USER 65532:65532
EXPOSE 8090
ENTRYPOINT ["/app/monitor-demo"]
