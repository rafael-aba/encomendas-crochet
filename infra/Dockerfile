# syntax=docker/dockerfile:1
#
# Built from the repository root (the build context), so it can reach both
# frontend/ and backend/:
#
#   docker buildx build -f infra/Dockerfile .      (or `make image`)
#
# GitHub Actions builds it for linux/amd64 (TrueNAS SCALE) and pushes it to
# ghcr.io. What's left out of the context is in Dockerfile.dockerignore.
#
# Three stages: build the frontend, build the Go binary with the frontend
# embedded, then copy only the binary into a minimal image. The first two
# run on the build machine's own architecture ($BUILDPLATFORM) and Go
# cross-compiles, so nothing is emulated.

FROM --platform=$BUILDPLATFORM node:22.20.0-alpine AS web
WORKDIR /src/frontend
# Dependencies first: this layer is reused until package*.json changes.
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci
COPY frontend/ ./
# Vite writes the build to ../backend/web/dist, i.e. /src/backend/web/dist.
RUN npm run build


FROM --platform=$BUILDPLATFORM golang:1.27.4-alpine AS build
ARG TARGETOS TARGETARCH
WORKDIR /src/backend
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/ ./
COPY --from=web /src/backend/web/dist ./web/dist
# CGO off: the binary is fully static and runs on an image with no C
# library. -trimpath and -s -w drop local paths and debug info.
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
      go build -trimpath -ldflags="-s -w" -o /out/server ./cmd/server


# distroless/static: just CA certificates, time zones and a non-root user.
# No shell or package manager, so very little to patch or attack.
FROM gcr.io/distroless/static-debian12:nonroot
# Links the package on ghcr.io to its GitHub repository.
LABEL org.opencontainers.image.source="https://github.com/rafael-aba/encomendas-crochet" \
      org.opencontainers.image.description="Encomendas de crochê: crochet orders with Google Calendar sync"
COPY --from=build /out/server /server
ENV LISTEN_ADDR=:8080
EXPOSE 8080
USER nonroot:nonroot
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s CMD ["/server", "healthcheck"]
ENTRYPOINT ["/server"]
