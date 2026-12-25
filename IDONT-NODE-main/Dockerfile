FROM --platform=$BUILDPLATFORM golang:1.27.3-alpine AS builder

ARG TARGETOS
ARG TARGETARCH
# Keep the container build reproducible and aligned with Makefile's tested Xray baseline.
ARG XRAY_TAG=v26.10.21
ARG MTG_VERSION=v2.3.0

RUN apk update && apk add --no-cache make

WORKDIR /src

COPY go* .
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} make NAME=main build
# install_xray also installs the pinned geo files (Makefile install_geofiles) and fails the build unless xray loads them
RUN GOOS=${TARGETOS} GOARCH=${TARGETARCH} XRAY_TAG=${XRAY_TAG} make install_xray
RUN mkdir -p /out && GOBIN=/out GOOS=${TARGETOS} GOARCH=${TARGETARCH} CGO_ENABLED=0 go install github.com/9seconds/mtg/v2@${MTG_VERSION}

FROM alpine:latest AS rathole
ARG TARGETARCH
ARG RATHOLE_VERSION=v0.5.0
RUN apk add --no-cache curl unzip
RUN case "$(uname -m)" in \
      x86_64) A=x86_64-unknown-linux-gnu ;; \
      aarch64) A=aarch64-unknown-linux-musl ;; \
      *) echo "unsupported arch" >&2; exit 1 ;; \
    esac \
 && curl -fsSL -o /tmp/r.zip "https://github.com/rathole-org/rathole/releases/download/${RATHOLE_VERSION}/rathole-${A}.zip" \
 && unzip -o /tmp/r.zip -d /out && chmod +x /out/rathole

FROM alpine:latest

LABEL org.opencontainers.image.source="https://github.com/durwinam/IDONT-NODE"

RUN apk update && apk add --no-cache ca-certificates wireguard-tools nftables iproute2 procps gcompat

WORKDIR /app
COPY --from=builder /src/main /app/main
COPY --from=builder /usr/local/bin/xray /usr/local/bin/xray
COPY --from=builder /usr/local/share/xray /usr/local/share/xray
COPY --from=builder /out/mtg /usr/local/bin/mtg
COPY --from=rathole /out/rathole /usr/local/bin/rathole

ENTRYPOINT ["./main"]
