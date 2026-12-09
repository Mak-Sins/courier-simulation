FROM golang:1.26-alpine AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o /out/courier-simulator ./cmd/courier-simulator

FROM alpine:3.22
RUN addgroup -S courier && adduser -S -G courier courier
WORKDIR /app
COPY --from=build --chown=courier:courier /out/courier-simulator /app/courier-simulator

USER courier
EXPOSE 8090
HEALTHCHECK --interval=10s --timeout=3s --start-period=10s --retries=3 \
  CMD wget -q -T 2 -O - http://127.0.0.1:8090/health/live >/dev/null || exit 1
ENTRYPOINT ["/app/courier-simulator"]
