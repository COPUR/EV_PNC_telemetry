# EV_PNC_telemetry — TOGAF ADM & SDLC Backlog

## Completed (Wave 1)
- [x] **TEL-01 (`C-01`, `T-CP-01`, `T-CP-02`)**: Versioned corridor route geometries (`M`, `A1`–`A4`) with SHA-256 manifests, cluster rules, and deterministic `cmd/corridor-index` CLI.
- [x] **TEL-02 (`T-CP-10`, `CP-DATA-001`)**: `internal/ingest` live status & power ingestion enforcing the 15-minute freshness window (`LIVE` -> `STALE`/`UNKNOWN`) and ADR-0010/0011 outbox events for `ev.telemetry.evse-availability-changed.v1`.
- [x] **TEL-03 (`T-CP-11`, `CP-DATA-002`, `CP-DATA-003`, `CP-IDLE-004`)**: `internal/history` append-only fault/outage log, simultaneous-session power sharing capture, and weekday/hour/peak arrival profiles.
- [x] **TEL-04 (`T-CP-12`, `CP-DATA-004`)**: `internal/epdk` reconciliation engine detecting missing stations, coordinate drift, power mismatches, and connector mismatches.
- [x] **TEL-05 (`cmd/telemetryd`)**: Stdlib HTTP health, readiness, summary, ingest, and outbox service with pinned non-root `Dockerfile` and SHA-pinned Go CI.

## Next Waves (Wave 2–3)
- [ ] **TEL-06 (`C-02`, `X-06`)**: Wire PostgreSQL/TimescaleDB persistence, transactional outbox relay to Kafka, and shared `X-06` contract test once `X-02`/`X-03` land.
- [ ] **TEL-07 (`v1` Geometries)**: Replace draft `v0` corridor waypoints with routed road-network GeoJSON geometries (`v1`) after routing data source sign-off.
