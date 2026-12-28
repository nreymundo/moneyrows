# syntax=docker/dockerfile:1@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183

# Debian Go and Node LTS images share a glibc base and include the build tools
# needed by Air, race tests, and the frontend toolchain.
FROM golang:1.27.0-bookworm@sha256:ded31c68586d2e49e760acc2e65a884b23d032e9bbbed0ae0c55abd3fcaf4452 AS dev
ENV MONEYROWS_IN_CONTAINER=1 \
    COREPACK_HOME=/usr/local/share/corepack \
    COREPACK_ENABLE_DOWNLOAD_PROMPT=0
COPY --from=node:24.24.0-bookworm-slim@sha256:57701ab7c5e907b8a28c043c4ae5dad66156fc2016bc05602f07d688cf2c0202 /usr/local/ /usr/local/

# Installed with go install @version so the linter never alters the pinned
# generator dependency graph in go.mod.
ARG GOLANGCI_LINT_VERSION=2.16.0

RUN apt-get update && apt-get install -y --no-install-recommends \
      bash ca-certificates curl gcc git make openssl tzdata \
    && rm -rf /var/lib/apt/lists/* \
    && corepack enable pnpm \
    && corepack prepare pnpm@10.28.2 --activate

WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download \
    && go build -o /usr/local/bin/air github.com/air-verse/air \
    && go build -o /usr/local/bin/oapi-codegen github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen \
    && go build -o /usr/local/bin/sqlc github.com/sqlc-dev/sqlc/cmd/sqlc \
    && GOBIN=/usr/local/bin go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v${GOLANGCI_LINT_VERSION} \
    && rm -rf /go/pkg /root/.cache/go-build
COPY scripts/dev-services.sh /usr/local/bin/dev-services.sh
RUN chmod 0755 /usr/local/bin/dev-services.sh

# Build the frontend only from the committed manifest and frozen lockfile.
FROM node:24.24.0-bookworm-slim@sha256:57701ab7c5e907b8a28c043c4ae5dad66156fc2016bc05602f07d688cf2c0202 AS frontend
ENV COREPACK_HOME=/usr/local/share/corepack \
    COREPACK_ENABLE_DOWNLOAD_PROMPT=0
RUN corepack enable pnpm && corepack prepare pnpm@10.28.2 --activate
WORKDIR /build/web
COPY web/package.json web/pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm build

# Compile with the frontend output produced in the isolated frontend stage.
FROM golang:1.27.0-bookworm@sha256:ded31c68586d2e49e760acc2e65a884b23d032e9bbbed0ae0c55abd3fcaf4452 AS backend
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates tzdata \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /build
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=frontend /build/web/dist ./web/dist
RUN CGO_ENABLED=0 GOOS=linux GOFLAGS=-mod=readonly go build -trimpath -ldflags='-s -w' -o /moneyrows ./cmd/moneyrows

# The runtime has no shell, package manager, development tools, mock provider,
# fixtures, importer, or frontend runtime.
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab AS production
COPY --from=backend /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=backend /usr/share/zoneinfo /usr/share/zoneinfo
COPY --from=backend /moneyrows /moneyrows
USER 65532:65532
EXPOSE 8080
EXPOSE 9090
ENTRYPOINT ["/moneyrows"]
