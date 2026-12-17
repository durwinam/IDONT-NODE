FROM --platform=$BUILDPLATFORM golang:1.27.3-alpine AS builder

ARG TARGETOS
ARG TARGETARCH
# Keep the container build reproducible and aligned with Makefile's tested Xray baseline.
ARG XRAY_TAG=v26.10.21
ARG MTG_VERSION=v2.3.0

RUN apk add --no-cache make curl bash unzip ca-certificates

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} make NAME=main build
# install_xray also installs the pinned geo files (Makefile install_geofiles) and fails the build unless xray loads them
RUN GOOS=${TARGETOS} GOARCH=${TARGETARCH} XRAY_TAG=${XRAY_TAG} make install_xray
RUN mkdir -p /out && GOBIN=/out GOOS=${TARGETOS} GOARCH=${TARGETARCH} CGO_ENABLED=0 go install github.com/9seconds/mtg/v2@${MTG_VERSION}

FROM alpine:3.22

LABEL org.opencontainers.image.source="https://github.com/durwinam/IDONT-NODE"

RUN apk add --no-cache ca-certificates wireguard-tools nftables iproute2 procps

WORKDIR /app
COPY --from=builder /src/main /app/main
COPY --from=builder /usr/local/bin/xray /usr/local/bin/xray
COPY --from=builder /usr/local/share/xray /usr/local/share/xray
COPY --from=builder /out/mtg /usr/local/bin/mtg

ENTRYPOINT ["./main"]
