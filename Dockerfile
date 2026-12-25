# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY main.go ./
COPY internal ./internal
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w" -o /out/slotpoll .
RUN mkdir /out/data

FROM alpine:3.24
COPY --from=build /out/slotpoll /usr/local/bin/slotpoll
COPY --from=build --chown=10001:10001 /out/data /data
VOLUME /data
USER 10001:10001
EXPOSE 8080
ENTRYPOINT ["slotpoll", "--listen=0.0.0.0:8080", "--db=/data/slotpoll.db"]
