# Both roles run this same image. Only Node launches forwarding workers.
FROM --platform=$BUILDPLATFORM golang:1.26.12-bookworm@sha256:d82c8c8dab5c865232fec0667bc1d1e7796800739ec1cac0c9ba88dd744adeb0 AS build
WORKDIR /src
ENV GOTOOLCHAIN=local CGO_ENABLED=0
COPY go.mod go.sum ./
ARG GOPROXY=https://proxy.golang.org,direct
RUN --mount=type=cache,target=/go/pkg/mod for n in 1 2 3; do go mod download && go mod verify && exit 0; sleep 3; done; exit 1
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY scripts/release-pins/ ./scripts/release-pins/
COPY scripts/host.go scripts/hopaxis-manage-linux.py ./scripts/
ARG TARGETARCH
ARG TARGETVARIANT
ARG VERSION=dev
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build mkdir -p /out /empty && GOOS=linux GOARCH="$TARGETARCH" GOARM="${TARGETVARIANT#v}" \
    go build -trimpath -buildvcs=false -ldflags "-s -w -X main.version=$VERSION" -o /out/hopaxis ./cmd/hopaxis

FROM --platform=$BUILDPLATFORM golang:1.26.12-bookworm@sha256:d82c8c8dab5c865232fec0667bc1d1e7796800739ec1cac0c9ba88dd744adeb0 AS workers
COPY scripts/fetch-drivers.sh /fetch-drivers.sh
ARG TARGETARCH
ARG TARGETVARIANT
RUN sh /fetch-drivers.sh "${TARGETARCH}${TARGETVARIANT}" /out

FROM scratch
ARG VERSION=dev
LABEL org.opencontainers.image.source="https://github.com/Loong1996/HopAxis" \
      org.opencontainers.image.title="HopAxis" org.opencontainers.image.version=$VERSION
ENV PATH=/usr/local/bin HOPAXIS_DATA=/data TMPDIR=/data
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build --chown=65532:65532 /empty /data
COPY --from=build --chown=65532:65532 /empty /node-packages
COPY --from=build /out/hopaxis /usr/local/bin/hopaxis
COPY --from=workers /out/ /usr/local/bin/
COPY licenses/ /usr/share/licenses/hopaxis/
USER 65532:65532
WORKDIR /data
VOLUME ["/data"]
ENTRYPOINT ["/usr/local/bin/hopaxis"]
CMD ["help"]
