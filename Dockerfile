# Cypress: a static Go binary on distroless, running as nonroot (uid 65532).
FROM golang:1.24-bookworm AS build
WORKDIR /src
COPY go.mod ./
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/cypress ./cmd/cypress

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/cypress /cypress
ENV CYPRESS_ADDR=:8080 CYPRESS_DATA_DIR=/data DENDROPHYLAX_SOCKET=/run/dendrophylax/dendrophylax.sock
VOLUME /data
EXPOSE 8080
HEALTHCHECK NONE
ENTRYPOINT ["/cypress"]
