# EV_PNC_telemetry — Active TODO Checklist

- [x] Consolidate `C-01` corridor index, `CLAUDE.md`, and `.github/CODEOWNERS` onto `main`.
- [x] Implement `internal/ingest`, `internal/history`, `internal/epdk`, and `cmd/telemetryd` with zero external dependencies.
- [x] Add pinned non-root `Dockerfile`, SHA-pinned `go.yml`, `auditor.yml` (`review / verdict`), `review.yml`, and artifact guardrails in `.gitignore`.
- [ ] Connect `internal/ingest` and `internal/history` to TimescaleDB/PostGIS storage and Kafka outbox relay after `X-02`/`X-03`.
- [ ] Schedule nightly `corridor-index` and weekly `epdk` reconciliation cron jobs in `EV_PNC_infra`.
