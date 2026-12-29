FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY embed.go LICENSE THIRD_PARTY_LICENSES.txt ./
COPY cmd ./cmd
COPY scripts ./scripts
COPY deploy/*.compose.yml ./deploy/
ARG VERSION=dev
# Both kinds, because the hub also hands the program to new machines.
RUN for arch in amd64 arm64; do \
      CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o /out/linux-$arch ./cmd/wg-m-core || exit 1; \
    done

FROM alpine:3.23
RUN apk add --no-cache nftables iptables
COPY --from=build /out /usr/local/share/wg-m-core
ARG TARGETARCH
RUN ln -s /usr/local/share/wg-m-core/linux-$TARGETARCH /usr/local/bin/wg-m-core
ARG VERSION=dev
LABEL org.opencontainers.image.title="wg-m-core" \
      org.opencontainers.image.description="A small private WireGuard network you drop onto a server" \
      org.opencontainers.image.source="https://github.com/kadi1m/wg-m-core" \
      org.opencontainers.image.licenses="MIT" \
      org.opencontainers.image.version="$VERSION"
VOLUME /data
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s CMD ["wg-m-core", "health"]
ENTRYPOINT ["wg-m-core"]
CMD ["serve"]
