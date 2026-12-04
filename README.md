# EV_PNC_telemetry

Corridor EVSE spatial indexing, live availability ingestion, fault/occupancy history, and EPDK/Şarj@TR reconciliation service for the İstanbul–Bodrum EV Plug & Charge corridor pilot.

## 1. Point of View and value pitch

- **Point of view:** `EV_PNC_telemetry` is the platform's charger-data foundation — a neutral, deterministic Go service that turns fragmented CPO live feeds, static EPDK station lists, and corridor route geometries into one trustworthy EVSE availability truth.
- **Business value:** Protects driver trust and pilot decision quality by enforcing a strict 15-minute live-freshness boundary (`KPI-7 >= 70%`), surfacing power-sharing degradation (`KPI-6`), and detecting EPDK/Şarj@TR vs corridor discrepancies (`CP-DATA-004`) before bad station data degrades routing or gate `K1` evidence.
- **Product value:** Gives `EV_PNC_planner` and `EV_PNC_pilot-analytics` clean, corridor-tagged (`M`, `A1`–`A4`, Oksijen clusters) EVSE availability snapshots, historical occupancy profiles, and `ev.telemetry.evse-availability-changed.v1` events without exposing downstream consumers to raw CPO/hub feeds.

## 2. Exposed services and contracts

The table below reflects the repository manifest state. CI fails if it drifts once manifest automation (`PLT-71` / `PLT-75`) is enabled after the `PLT-76` two-repo pilot.

| Service | Interface (REST / event / MCP) | Version | Exposure (public / partner / internal) | Spec (Swagger / OpenAPI / AsyncAPI / MCP) | ASP catalog |
|---|---|---|---|---|---|
| `telemetryd` (`telemetry-api`) | REST (`/healthz`, `/readyz`, `/summary`, `/ingest`, `/evses/{uid}`, `/outbox`) | `v0` (unversioned HTTP routes; no OpenAPI file yet) | internal | pending — OpenAPI `3.1.0` contract gap (`telemetry-api`) | gated on `PLT-76` pilot |
| `telemetry-server` availability feed | Kafka event (`ev.telemetry.evse-availability-changed.v1`) | `v1` | internal | pending — AsyncAPI `3.0.0` / Avro schema in `EV_PNC_ocpi-model` (`X-03`) | gated on `PLT-76` pilot |

## 3. ASP registration (Api-Souq-Plus)

- **Manifest:** none yet — manifest filename (`api-manifest.yaml` / `.api-manifest.yaml`) and schema are governed by `PLT-70` and the `PLT-76` two-repo pilot.
- **Last registered:** not yet registered — ASP catalog integration and automated README badge updates are gated on the `PLT-76` pilot (`EV_PnC_Consent_contracts` + one runtime service); bulk pushes across 81 repositories are prohibited.
- **How it stays current:** Once `PLT-76` lands, a GitHub App scoped exclusively to `COPUR/Api-Souq-Plus` (no cross-repo write PATs) will open or update a per-service shard PR on every push to `main` and every release tag. Re-import is idempotent (unchanged SHA/specs produce no diff), OpenAPI `3.x` is normalized to `3.1`, and this badge/version line will be updated automatically rather than by hand.

## 4. Architecture Vision (BDAT)

- **Vision last reviewed:** `2026-12-04 Europe/Istanbul` — Drafted under `TEL-21` (`application-architect`); pending layer-owner reviews — Business: `business-architect`; Data: `data-architect`; Application: `application-architect`; Technology: `technology-architect`; Pipeline: `cicd-devsecops`. Next review due `2027-06-02` (180-day target-4 cadence).
- **ADRs and diagrams:** [ADR-0008 Kafka backbone](https://github.com/COPUR/EV_PNC_docs/blob/main/docs/architecture/kafka-backend/adr/0008-kafka-event-backbone.md), [ADR-0010 Event contracts](https://github.com/COPUR/EV_PNC_docs/blob/main/docs/architecture/kafka-backend/adr/0010-event-contracts-and-topic-conventions.md), [ADR-0011 Delivery & outbox](https://github.com/COPUR/EV_PNC_docs/blob/main/docs/architecture/kafka-backend/adr/0011-delivery-guarantees-and-sagas.md), [ADR-0012 rev 0.5 Runtime](https://github.com/COPUR/EV_PNC_docs/blob/main/docs/architecture/kafka-backend/adr/0012-runtime-and-frameworks.md), [ADR-0021 Zero-Python](https://github.com/COPUR/EV_PNC_docs/blob/main/docs/adr/0021-zero-python-enterprise-stack-guardrail.md), and [Corridor index design](docs/corridor-index.md).

```mermaid
flowchart LR
    OCPI["OCPI / Hub Feeds\n(ocpi-emsp, hub-gateway)"] -->|"POST /ingest"| Ingest["internal/ingest\n15-min freshness rule"]
    EPDK["EPDK / Şarj@TR List"] --> Reconcile["internal/epdk\nCP-DATA-004 reconciliation"]
    Geom["corridor/geometries/v0\n(M, A1..A4 + clusters)"] --> Index["cmd/corridor-index\n2 km buffer tagger"]
    Ingest --> History["internal/history\nFault, power-share & profiles"]
    Ingest --> Outbox["Outbox\nev.telemetry.evse-availability-changed.v1"]
    Outbox -->|"Kafka (target)"| Downstream["EV_PNC_planner &\nEV_PNC_pilot-analytics"]
```

### 4.1 Business (owner: business-architect)

- **Current state:** Supports corridor EVSE spatial indexing (`M`, `A1`–`A4` within `2 km` per `CP-GEO-002`), live status freshness classification (`LIVE`/`STALE`/`UNKNOWN` with 15-minute threshold per `CP-DATA-001`), fault/occupancy & simultaneous-session power-sharing history (`CP-DATA-002`, `CP-DATA-003`, `CP-IDLE-004`), and EPDK/Şarj@TR weekly discrepancy reporting (`CP-DATA-004`). `user_listed` candidates carry `k1_evidence: false` so unverified scope entries never inflate `K1` coverage.
- **Target vision:** Reach depth `4` (`business-depth-map.md`) with verified `v1` road-network geometries, nightly automated corridor index rebuilds, live OCPI/hub/EPDK adapters feeding `KPI-7 >= 70%`, and documented operator/data-steward journeys.
- **Gaps:** Draft `v0` geometries (`quality: draft-waypoints`) await routed `v1` road geometries (`TEL-07`); `user_listed` candidates in `corridor/candidates/user-listed.json` lack verified coordinates; Oksijen cluster IDs are placeholder name matches; personas/journeys and EPDK public-API regulatory sign-off (`TR-08` / `C-01` / `C-03`) remain open.

### 4.2 Data (owner: data-architect)

- **Current state:** Stores immutable SHA-256 pinned GeoJSON geometries (`corridor/geometries/v0/manifest.json`), deterministic sorted JSON index outputs, in-memory freshness/history/outbox records keyed by `evseUid` (`public` data class per `topics.csv` for `ev.telemetry.evse-availability-changed.v1`, `12` partitions, compacted), and zero PII (`DP-5`).
- **Target vision:** PostgreSQL + TimescaleDB (two-season telemetry retention per `CP-DATA-002`) + PostGIS GiST index (`02-tech-stack.md` §1/§4), Redis-compatible read cache, transactional outbox relay to Kafka 4.3.2 KRaft (`ADR-0023`), and Avro schema enforcement (`X-03`).
- **Gaps:** Persistence and Kafka consumer/relay (`ev.roaming.evse-status-changed.v1`, `ev.roaming.session-updated.v1`, `ev.hub.evse-status-changed.v1`, `ev.trip.arrival-observed.v1`, and `ev.telemetry.evse-availability-changed.v1` outbox relay) are in-memory stubs (`TEL-06` / `X-02` / `X-03` pending); `telemetryd` outbox does not yet carry CloudEvents headers (`ce_id`, `traceparent` per `ADR-0010` / `ADR-0023`).

### 4.3 Application (owner: application-architect)

- **Current state:** Pure Go packages (`internal/geo`, `internal/corridor`, `internal/ingest`, `internal/history`, `internal/epdk`) behind `cmd/corridor-index` CLI and `cmd/telemetryd` HTTP server (`/healthz`, `/readyz`, `/summary`, `/ingest`, `/evses/{uid}`, `/outbox`). Matches `components_v2_1.csv` (`telemetry-api` `Ca=4 Ce=1 I=0.20`, `telemetry-server` `Ca=0 Ce=2 I=1.00`).
- **Target vision:** API-first `OpenAPI 3.1.0` contract (`telemetry-api`) with `/v1/` URI versioning and RFC 9457 `application/problem+json` errors (`api-versioning-and-sunset-policy.md`), `AsyncAPI 3.0.0` event contract, and `X-06` shared Go template + redelivery contract test parity with `EV_PNC_planner`.
- **Gaps:** No `openapi/telemetry-v1.yaml` or `asyncapi/` contract file yet; HTTP routes currently omit `/v1/` prefix and RFC 9457 `ProblemDetails`; Kafka consumers and `X-06` Go outbox/redelivery conformance tests remain to be wired (`TEL-06`).

### 4.4 Technology (owner: technology-architect; cicd-devsecops for the pipeline)

- **Current state:** Go stdlib only (`GOPROXY=off`, zero external dependencies); `go.mod` specifies `go 1.24`, while `Dockerfile` builds static binaries on `golang:1.27-alpine3.21` and runs as non-root `USER telemetry` (`uid 10001`) on `alpine:3.21`. CI runs `gofmt -l .`, `go vet ./...`, `go test -race ./...` (`.github/workflows/go.yml`), `EV_PNC_infra-modules@f00e29f8` (`forbid-python: true`, `gitleaks`), and `review / verdict` pinned to `36e19a31` (`req-id-pattern: ""`).
- **Target vision:** Align `go.mod` to Go `1.27` (`ADR-0012 rev 0.5`, `ADR-0021`), deploy to Türkiye dual-region Managed Kubernetes (`tr-istanbul-1` + `tr-ankara-1`, `ADR-0020`), pass `COPUR/cvedetector` image scans, and emit OpenTelemetry `traceparent` spans across HTTP and Kafka (`ADR-0022`, `ADR-0023`).
- **Gaps:** `go.mod` (`1.24`) lags `Dockerfile` (`golang:1.27-alpine3.21`) and `ADR-0021` (`1.27`); OpenTelemetry instrumentation, TimescaleDB/PostGIS Helm/secret wiring, and `X-02` Strimzi Kafka integration remain open.

## 5. Domain position, rules, KPIs and compliance

- **Domain position:** `Telemetry / Charger Data Foundation` (`EV_PNC_telemetry`, Supporting domain, target depth `4`). Upstream neighbours: `EV_PNC_ocpi-emsp` and `EV_PNC_hub-gateway` (Conformist/ACL feeds into `ingest`), `EV_PNC_planner` (`ev.trip.arrival-observed.v1` feedback loop declared in `topics.csv`). Downstream consumers: `EV_PNC_planner` (`telemetry-api` + `ev.telemetry.evse-availability-changed.v1`) and `EV_PNC_pilot-analytics` (`CP-KPI` / `K1`).
- **Key business rules:**
  - `CP-GEO-002`: Tag every EVSE within `2 km` of corridor geometries (`M`, `A1`–`A4`) with family codes and cluster labels; `user_listed` stations remain `k1_evidence: false` until verified.
  - `CP-DATA-001`: Enforce the 15-minute live status freshness threshold (`LIVE` vs `STALE` vs `UNKNOWN`).
  - `CP-DATA-002`, `CP-DATA-003`, `CP-IDLE-004`: Retain append-only fault/occupancy/power-sharing history for occupancy profiles and `KPI-6`.
  - `CP-DATA-004`: Reconcile corridor EVSE records weekly against EPDK / Şarj@TR lists (`missing_in_corridor`, `missing_in_epdk`, coordinate/power/connector drift).
  - `DP-5` / `AP-7`: Public EVSE telemetry only (zero driver/vehicle PII); stale or missing live data degrades visibly to historical profiles rather than failing silently.
- **KPIs:** Directly feeds **`KPI-7`** (Live data coverage `>= 70%`, updated within 15 minutes) and **`KPI-6`** (Power-sharing drop `<= 25%`), and supplies corridor geometry/index evidence for **`K1`** (`>= 120` EVSEs, `>= 45` DC) — defined in [EV_PNC_docs `kpis.md`](https://github.com/COPUR/EV_PNC_docs/blob/main/docs/pilot/kpis.md) and [go-no-go.md](https://github.com/COPUR/EV_PNC_docs/blob/main/docs/pilot/go-no-go.md).
- **Regulatory notes:** Handles station/infrastructure data (`public` data class); EPDK Şarj@TR third-party live API availability and routing-network data licensing remain open (`docs/corridor-index.md`, `scope.md` §4). No unverified regulatory claims are made here.
- **Requirements:** [EV_PNC_docs `spec.md`](https://github.com/COPUR/EV_PNC_docs/blob/main/docs/pilot/spec.md) (`CP-GEO-001..002`, `CP-DATA-001..004`, `CP-IDLE-004`), [tasks.md](https://github.com/COPUR/EV_PNC_docs/blob/main/docs/pilot/tasks.md) (`T-CP-01..02`, `T-CP-10..12`), and [BACKLOG.md](BACKLOG.md).
- **Business-depth rating:** `3` (Target `4`) — last reviewed `2026-12-04 Europe/Istanbul` by `application-architect` (`TEL-21`, pending `business-architect` and remaining BDAT layer-owner reviews). Next pass due `2027-06-02` (or when `TEL-06`/`TEL-07` land).

## Capabilities

| Package / Binary | Purpose | Spec / Card |
|---|---|---|
| `internal/geo` | WGS84 Haversine distance & polyline buffer projection | `CP-GEO-002` |
| `internal/corridor` | Versioned GeoJSON geometries (`M`, `A1`–`A4`), cluster rules, K1 evidence index | `C-01`, `T-CP-01`, `T-CP-02` |
| `internal/ingest` | Live status & power ingestion with 15-minute freshness rule (`LIVE`/`STALE`/`UNKNOWN`) and `ev.telemetry.evse-availability-changed.v1` outbox | `CP-DATA-001`, `ADR-0010`, `ADR-0011` |
| `internal/history` | Append-only status/fault log, outage duration tracking, simultaneous-session power sharing, weekday/hour/peak arrival profiles | `CP-DATA-002`, `CP-DATA-003`, `CP-IDLE-004` |
| `internal/epdk` | Weekly reconciliation against the EPDK charging-station list & Şarj@TR | `CP-DATA-004` |
| `cmd/corridor-index` | Deterministic CLI producing the corridor EVSE index JSON | `C-01` |
| `cmd/telemetryd` | HTTP server exposing `/healthz`, `/readyz`, `/summary`, `/ingest`, `/evses/{uid}`, and `/outbox` | `T-CP-10` |

## Quickstart & Verification

```bash
# Run formatting, static checks, and race-enabled unit tests offline
test -z "$(gofmt -l .)"
GOPROXY=off go vet ./... && GOPROXY=off go test -race ./...

# Build the corridor index on sample data
go run ./cmd/corridor-index --evse testdata/evse-sample.json --out index.json

# Start the telemetry HTTP service
go run ./cmd/telemetryd --addr :8080
```

Apache-2.0.
