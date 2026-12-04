# EV_PNC_telemetry

Corridor EVSE spatial indexing, live availability ingestion, fault/occupancy history, and EPDK station reconciliation for the İstanbul–Bodrum EV Plug & Charge corridor pilot.

**Owning squad:** TEL Telemetry (`telemetry-agent`, Kaneo board `TEL`)  
**Runtime:** Go (standard library only; zero external module dependencies), PostgreSQL with TimescaleDB and PostGIS, Redis-compatible cache, Kafka (`ev.telemetry.evse-availability-changed.v1`).

## Capabilities

| Package / Binary | Purpose | Spec / Card |
|---|---|---|
| `internal/geo` | WGS84 Haversine distance & polyline buffer projection | `CP-GEO-002` |
| `internal/corridor` | Versioned GeoJSON geometries (`M`, `A1`–`A4`), cluster rules, K1 evidence index | `C-01`, `T-CP-01`, `T-CP-02` |
| `internal/ingest` | Live status & power ingestion with 15-minute freshness rule (`LIVE`/`STALE`/`UNKNOWN`) and `ev.telemetry.evse-availability-changed.v1` transactional outbox | `CP-DATA-001`, `ADR-0010`, `ADR-0011` |
| `internal/history` | Append-only status/fault log, outage duration tracking, simultaneous-session power sharing, weekday/hour/peak arrival profiles | `CP-DATA-002`, `CP-DATA-003`, `CP-IDLE-004` |
| `internal/epdk` | Weekly reconciliation against the EPDK charging-station list & Şarj@TR (`missing_in_corridor`, `missing_in_epdk`, `wrong_coordinates`, `wrong_power`, `wrong_connector`) | `CP-DATA-004` |
| `cmd/corridor-index` | Deterministic CLI producing the corridor EVSE index JSON | `C-01` |
| `cmd/telemetryd` | HTTP server exposing `/healthz`, `/readyz`, `/summary`, `/ingest`, `/evses/{uid}`, and `/outbox` | `T-CP-10` |

## How to Run

```bash
# Build the corridor index on sample data
go run ./cmd/corridor-index --evse testdata/evse-sample.json --out index.json

# Start the telemetry HTTP service (default :8080)
go run ./cmd/telemetryd --addr :8080
```

## How to Test

```bash
# Verify formatting, static checks, and all unit + end-to-end tests offline
test -z "$(gofmt -l .)"
GOPROXY=off go vet ./...
GOPROXY=off go test -race ./...

# Run the end-to-end walking-skeleton smoke test directly
GOPROXY=off go test -v -race -run TestEndToEndSmoke ./cmd/telemetryd
```

## HTTP Endpoints (`telemetryd`)

- `GET /healthz` — liveness probe (`{"status":"ok"}`)
- `GET /readyz` — readiness probe (`200 ready` / `503 not_ready`)
- `GET /summary` — freshness breakdown (`live_count`, `stale_count`, `unknown_count`), active outages, and pending outbox count
- `POST /ingest` — ingest normalized `StatusUpdate` (`OCPI_PUSH`, `OCPI_PULL`, `HUBJECT_OICP`, `GIREVE_OCPI`)
- `GET /evses/{uid}` — evaluated freshness & availability for a single EVSE
- `GET /outbox` — inspect pending `ev.telemetry.evse-availability-changed.v1` outbox messages

## Container Build

```bash
docker build -t ev-pnc-telemetry:local .
```

The `Dockerfile` builds static binaries using pinned `golang:1.27-alpine3.21` and runs as non-root `USER telemetry` (`uid 10001`) on `alpine:3.21`.

## Governance & CI

- Apache-2.0 licensed (`LICENSE`); zero external Go dependencies (`GOPROXY=off`).
- CI enforces `gofmt -l .`, `go vet ./...`, `go test -race ./...`, `gitleaks`, `audit.py`, and AI PR review (`review / verdict`).
