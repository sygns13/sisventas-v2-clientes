# CLAUDE.md — sisventas-v2/clientes

Guía para Claude Code en este repo. Spec: [`../../.specs/05-clientes/`](../../.specs/05-clientes/) (requirements, design, tasks). Reglas generales y ADR: `../../.specs/README.md`, `../../.specs/adr/`. Generado desde `plataforma/templates/go-service` (01-plataforma T7).

## Qué es

Servicio Go `clientes` de la v2: REST bajo `/api/clientes` detrás de Traefik, PostgreSQL propio (database `clientes`, RLS por tenant), eventos por outbox → NATS (stream `CLIENTES`). Trae el *walking skeleton* `pings` (POST/GET + evento `PingRegistrado` + consumidor contador) como ejemplo y prueba de humo: se reemplaza por el dominio real.

## Comandos

Requisitos: Go 1.26, Docker, `task`; repos hermanos `../libs-go` (go.mod: `replace`) y `../plataforma` (`.env`, `versions.env`, stack local).

- `task build` — `go build ./...`
- `task test` — unitarias (`go test -short ./...`). **Una sola prueba:** `task test -- -run TestNuevoPing ./internal/dominio` (o `go test -short -run TestRutas ./internal/adaptadores/http`).
- `task test:integracion` — todas, con PostgreSQL y NATS en Testcontainers (`test/integracion`). `task test:race` — con `-race` en contenedor.
- `task lint` — golangci-lint en contenedor (`.golangci.yml`); `gofmt -l .`
- `task sqlc` — regenera `internal/adaptadores/pg/sqlc` desde `queries/*.sql` y `migrations/` (versionar el resultado).
- `task up` — construye la imagen y levanta el servicio (perfil `servicios`). Antes, en `../plataforma`: `task up`. Logs: `task logs`.
- `task e2e` — punta a punta por `https://app.sisventas.localhost/api/clientes` con tokens reales del IdP (401 sin token en el borde, RLS entre empresas A y B): outbox → NATS → consumidor, traza en Tempo (Grafana) y p95 del outbox. Requiere en `../identidad` `task up` y `task k6 -- semilla.js` (usuarios sintéticos).
- `gitleaks detect` — escaneo de secretos.

## Arquitectura (hexagonal, 01-plataforma design §6)

- `cmd/clientes/main.go`: wiring. Config `SV_*` (`config.Load`) y `SV_IDP_*` (`auth.Config`), `obs.Setup`, verificador JWT (`auth.NewVerifier`; `auth.Check` en `/health/ready`), `datos.Migrate` (rol `_owner`; primero las de plataforma de libs-go), pools `_app` (RLS) y `_relay` (outbox), **dos** conexiones NATS (relay y consumidores, R86), `httpx` + `idem`, `eventos.RunRelay`, consumidores. `clientes salud` = healthcheck (distroless, sin shell).
- `internal/dominio`: entidades y reglas puras (sin E/S). `internal/aplicacion`: casos de uso y puertos.
- `internal/adaptadores/http` (paquete `httpapi`): rutas chi, errores RFC 9457 (`problem`). Auth (02-identidad T6, ADR-019): `Opciones.Autenticacion` = `auth.HTTPMiddleware` (obligatorio; valida el JWT aunque la petición no venga por Traefik) + `RequiereEmpresa` (platform-admin y cuentas de servicio sin tenant → 403); el tenant sale del token (`tenant.From`), nunca de `X-Tenant-Id`. Permisos por endpoint: `auth.Require("recurso:accion")` con la política YAML del servicio en `auth.Config.Politica` (el ejemplo `pings` no exige permisos). Pruebas: `libs-go/auth/testkit` (IdP falso + `Suite`). `pg`: puertos con `datos.InTenantTx` + sqlc + `eventos.Enqueue` en la misma tx. `nats`: consumidores (`eventos.Consume`, inbox + efecto en una tx; DLQ `sv.dlq.<durable>`). `grpc`, `graphql`: vacíos hasta que la spec los pida.
- `migrations/*.sql` (goose, embebidas): tabla de negocio con `tenant_id uuid NOT NULL`, clave con `tenant_id` y `SELECT plataforma.habilitar_rls('tabla');`.
- `compose.clientes.yaml`: fragmento incluido por `plataforma/compose.servicios.yaml` (labels de Traefik con `sv-ratelimit@file,sv-forwardauth@file`, en ese orden: `task borde:verificar` en plataforma, R143/R144; redes `sv-edge`/`sv-internal`, DSN y NATS desde `plataforma/.env`, `SV_IDP_ISSUER` público y `SV_IDP_JWKS_URL` interno).
- `Dockerfile`: multi-stage → distroless `nonroot`; libs-go entra como contexto adicional (`--build-context libs-go=../libs-go`).

## Reglas de oro

- No modificar nada fuera de `sisventas-v2/`. El legado (`Angular-Frontend`, `Java-Backend`, `bd`) es solo lectura.
- Sin secretos en git: `.env`, certificados y llaves en `.gitignore`; `gitleaks detect` limpio. No copiar secretos del legado.
- E/S no bloqueante, deadlines y cancelación (ADR-007): todo recibe `ctx` y lo respeta. Multiempresa: tenant del token + RLS (ADR-005); nunca filtrar por un tenant del cuerpo.
- Efectos entre servicios solo por outbox → NATS; consumidores idempotentes (ADR-015).
- Si una decisión no está en la spec o en una ADR aceptada: detenerse y preguntar.
- Rama principal `master`. Una tarea de `tasks.md` = una rama `tarea/<spec>-<Tn>` = un PR. Commits convencionales. Sin merge sin revisión del usuario.
- Al terminar una tarea: marcar la casilla en `.specs/<spec>/tasks.md`, actualizar `trazabilidad.md`/`preguntas.md` si corresponde y este archivo si cambian comandos o convenciones.
