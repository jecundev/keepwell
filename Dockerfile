FROM golang:1.27-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /out/keepwell ./cmd/keepwell

FROM restic/restic:0.18.1 AS restic

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates wget \
  && rm -rf /var/lib/apt/lists/*
COPY --from=restic /usr/bin/restic /usr/bin/restic
COPY --from=docker:27-cli /usr/local/bin/docker /usr/local/bin/docker
COPY --from=build /out/keepwell /usr/local/bin/keepwell
ENV KEEPWELL_DATA=/var/lib/keepwell
ENV KEEPWELL_LISTEN=:8080
VOLUME ["/var/lib/keepwell"]
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s CMD wget -qO- http://127.0.0.1:8080/healthz || exit 1
ENTRYPOINT ["keepwell"]
