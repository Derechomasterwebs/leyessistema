FROM golang:1.26-bookworm AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=2.0.0
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w -X main.Version=${VERSION}" -o /out/leyesserver ./cmd/leyesserver

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates poppler-utils weasyprint fonts-dejavu-core \
    && rm -rf /var/lib/apt/lists/* \
    && useradd --system --home /var/lib/leyesserver --shell /usr/sbin/nologin leyesserver \
    && mkdir -p /var/lib/leyesserver/cache/pdf /var/lib/leyesserver/uploads \
    && chown -R leyesserver:leyesserver /var/lib/leyesserver

COPY --from=builder /out/leyesserver /usr/bin/leyesserver
USER leyesserver
WORKDIR /var/lib/leyesserver
EXPOSE 8080
VOLUME ["/var/lib/leyesserver"]
ENTRYPOINT ["/usr/bin/leyesserver"]
CMD ["serve"]
