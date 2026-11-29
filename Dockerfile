FROM golang:1.27-alpine3.21 AS builder
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
COPY corridor ./corridor
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/telemetryd ./cmd/telemetryd
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/corridor-index ./cmd/corridor-index

FROM alpine:3.21
RUN adduser -D -u 10001 telemetry
WORKDIR /app
COPY --from=builder /out/telemetryd /usr/local/bin/telemetryd
COPY --from=builder /out/corridor-index /usr/local/bin/corridor-index
COPY corridor ./corridor
USER telemetry
EXPOSE 8080
ENTRYPOINT ["telemetryd"]
CMD ["--addr", ":8080"]
