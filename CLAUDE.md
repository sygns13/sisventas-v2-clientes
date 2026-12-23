# CLAUDE.md — sisventas-v2/clientes

Guía para Claude Code en este repo. Spec: [`../../.specs/05-clientes/`](../../.specs/05-clientes/) (requirements, design, tasks). Reglas generales y ADR: `../../.specs/README.md`, `../../.specs/adr/`. Generado desde `plataforma/templates/go-service` (01-plataforma T7).

## Qué es

Servicio Go `clientes` de la v2, dueño del adquirente: identidad tributaria y contacto, condición SUNAT, línea y bloqueo de crédito, proyección del crédito usado y "Clientes varios". REST bajo `/api/clientes` detrás de Traefik, PostgreSQL propio (database `clientes`, RLS por tenant), eventos por outbox → NATS (stream `CLIENTES`). No es dueño del saldo por cobrar (`10`) ni valida el crédito al vender (`09`). Estado: T5 (registro, modificación, activación, "Clientes varios" y crédito); condición SUNAT en T6, GraphQL y gRPC en T7.

## Comandos

Requisitos: Go 1.26, Docker, `task`; repos hermanos `../libs-go` (go.mod: `replace`) y `../plataforma` (`.env`, `versions.env`, stack local).

- `task build` — `go build ./...`
- `task test` — unitarias (`go test -short ./...`). **Una sola prueba:** `task test -- -run TestMigracionAlDia ./internal/catalogos` (o `go test -short -run TestRutas ./internal/adaptadores/http`).
- `task test:integracion` — todas, con PostgreSQL y NATS en Testcontainers (`clientes_test.go`: HTTP con dos tenants, contrapartes de la caracterización, carreras, kit de seguridad y logs sin datos personales; `varios_test.go`: consumidor de Organización; `credito_test.go`: crédito y consumidor de Caja con un productor falso; `esquema_test.go`: RLS A/B, privilegios de `_app`, catálogo 06, restricciones CLI-R1/R4, búsqueda, migraciones que bajan y suben; una tabla nueva con `tenant_id` debe agregarse a `tablasTenant`). Una: `go test -count=1 -run TestRLS_AislamientoEntreTenants ./test/integracion`. `task test:race` — con `-race` en contenedor.
- `task lint` — golangci-lint en contenedor (`.golangci.yml`); `gofmt -l .`
- `task sqlc` — regenera `internal/adaptadores/pg/sqlc` desde `queries/*.sql` y `migrations/` (versionar el resultado).
- `task catalogos:sync` — copia el catálogo 06 de `../contratos/catalogos` a `catalogos/` y regenera `migrations/00002_catalogos.sql`. `task catalogos:verificar` — copia contra su manifiesto, migración al día e igual a contratos (si está el repo).
- `task contratos:sync` — copia los JSON Schema de `../contratos/eventos` (`_comun`, `_tipos/clientes`, `clientes/`, `caja/SaldoClienteActualizado`) a `contratos/eventos` con manifiesto; ejecutarla si cambian. `task contratos:verificar` — copia contra su manifiesto e igual a contratos (si está el repo). Las pruebas de integración validan cada evento del outbox contra esa copia.
- `task -d ../plataforma up:clientes` — infra + observabilidad + identidad y el servicio sano. `task up` (este repo) solo reconstruye el servicio sobre un stack ya levantado. Logs: `task logs`.
- `task e2e` — por `https://app.sisventas.localhost/api/clientes`: 401 sin token en el borde, token real (VendA): alta, documento repetido, RUC inválido, modificación y desactivación, con sus eventos publicados en NATS; borra lo que crea. Requiere la semilla de usuarios (`task k6 -- semilla.js` en `../identidad`). T9 la amplía.
- `gitleaks detect` — escaneo de secretos.

## Arquitectura (hexagonal, 01-plataforma design §6)

- `cmd/clientes/main.go`: wiring. Config `SV_*` (`config.Load`) y `SV_IDP_*` (`auth.Config`), `obs.Setup`, verificador JWT con la política embebida (`auth.Check` en `/health/ready`), `datos.Migrate` (rol `_owner`; primero las de plataforma de libs-go), pools `_app` (RLS) y `_relay` (outbox), conexiones NATS del relay y de los consumidores (R86), `httpx` + `idem`, `eventos.RunRelay`, `natsapi.ConsumirOrganizacion`, `natsapi.ConsumirCaja`. `clientes salud` = healthcheck (distroless, sin shell).
- `internal/permisos`: `politica.yaml` (rol → `clientes:leer`, `clientes:editar`, `clientes:credito`; 05 §5.1) y su prueba de la matriz. Las cuentas de servicio del gRPC se agregan en T7.
- `internal/dominio`: entidades y reglas puras (sin E/S): `Cliente`, `Documento` (CLI-R2 con `libs-go/peru`), `Credito` derivado (CLI-R3), `Dinero` en céntimos. Errores: `ErrNoEncontrado` (404), `ErrVersion` (412), `ErrRequiereCredito` (403), `ErrInmutable`, `*ErrValidacion` y `*ErrDocumentoDuplicado` (422). Sus textos nunca llevan valores (CLI-NF3).
- `internal/aplicacion`: `Servicio` (casos de uso), puertos `Repositorio`/`Tx`, `ClienteVista` (la misma para REST y eventos). `Actor.Credito` = tiene `clientes:credito`. `CrearClientesVarios` y `ProyectarSaldo` corren en la tx de la inbox (`pg.TxDe`).
- Reglas de T4: cambiar el documento reinicia la condición SUNAT y, con línea > 0, exige `clientes:credito` (R380); no se activa un cliente con el documento inválido (R381); si la restricción única rechaza una carrera, el `clienteId` se lee en otra transacción.
- Reglas de T5 (`credito.go`): `PUT …/credito` audita (`MODIFICAR_CREDITO`) y publica solo si algo cambió, pero siempre revisa `If-Match` (R386). El saldo de Caja se descarta si su versión no es mayor que `credito_usado_version`; con el mismo importe solo guarda la versión (R385); no toca `actualizado_por` ni se audita. Una prueba que llame a un handler directo debe poner el tenant en `ctx` (`api.manejar`).
- `internal/adaptadores/http` (paquete `httpapi`): rutas chi, errores RFC 9457 (`problem`). Auth (02-identidad T6, ADR-019): `Opciones.Autenticacion` = `auth.HTTPMiddleware` (obligatorio; valida el JWT aunque la petición no venga por Traefik) + `RequiereEmpresa` (platform-admin y cuentas de servicio sin tenant → 403); el tenant sale del token (`tenant.From`), nunca de `X-Tenant-Id`. Permisos por endpoint: `auth.Require(permisos.Editar)`. Pruebas: `libs-go/auth/testkit` (IdP falso + `Suite`). `pg`: puertos con `datos.InTenantTx` + sqlc + `eventos.Enqueue` en la misma tx. `nats` (paquete `nats`): consumidor `clientes-organizacion` (`EmpresaRegistrada` → "Clientes varios"; `OrganizacionSnapshot` no se consume, ADR-015 §7); `clientes-caja` (`SaldoClienteActualizado` → crédito usado; cliente inexistente o payload inválido = `eventos.Permanente`, R384; `SaldosClienteSnapshot` pendiente, P-CLI-08); inbox + efecto en una tx; DLQ `sv.dlq.<durable>`. `grpc`, `graphql`: vacíos hasta que la spec los pida.
- `migrations/*.sql` (goose, embebidas; las de plataforma `outbox`/`inbox`/`idempotencia` vienen de libs-go con historial aparte): `00001_clientes.sql` = design §2 (`pg_trgm`, `unaccent_inmutable()`; RLS en `clientes` y `auditoria_credito`, esta solo alta y con FK compuesta `(tenant_id, cliente_id)`; `cache_contribuyente` y `tipos_documento_identidad` son globales, sin RLS, y el catálogo es de solo lectura para `_app`). `00002_catalogos.sql` = **generada** por `task catalogos:sync` (no editar); una versión nueva del catálogo va en una migración nueva. Todas tienen `Down`.
- Reglas del esquema que el caso de uso debe respetar: al insertar un documento que no es RUC hay que poner `condicion_sunat = 'NO_APLICA'` (el valor por defecto `DESCONOCIDO` viola `clientes_condicion_sin_ruc`); el formato del número (CLI-R2) **no** se valida en la BD, porque la migración carga inválidos del legado como inactivos: lo valida `libs-go/peru`. "Clientes varios": tipo `0`, número `-`, sin crédito y siempre activo (`clientes_varios_inmutable`).
- `credito_bloqueado` es solo el bloqueo manual. `bloqueado`, `disponible` y `motivoBloqueo` se derivan (CLI-R3; orden `NO_HABIDO` > `BLOQUEO_MANUAL` > `SIN_LINEA`). El crédito usado también sube `version` (R375).
- `catalogos/`: copia versionada de `contratos/catalogos` (SUNAT 06, 13 códigos). `internal/catalogos` + `cmd/catalogos`: copia, verificación y generación del SQL.
- Contratos en `../contratos`: `openapi/clientes.v1.yaml`, `proto/sv/clientes/v1`, `graphql/clientes.graphql`, `eventos/clientes/`, `eventos/caja/SaldoClienteActualizado` (consumido).
- `compose.clientes.yaml`: fragmento incluido por `plataforma/compose.servicios.yaml` (labels de Traefik con `sv-ratelimit@file,sv-forwardauth@file`, en ese orden: `task borde:verificar` en plataforma, R143/R144; redes `sv-edge`/`sv-internal`, DSN y NATS desde `plataforma/.env`, `SV_IDP_ISSUER` público y `SV_IDP_JWKS_URL` interno).
- `Dockerfile`: multi-stage → distroless `nonroot`; libs-go entra como contexto adicional (`--build-context libs-go=../libs-go`).

## Reglas de oro

- No modificar nada fuera de `sisventas-v2/`. El legado (`Angular-Frontend`, `Java-Backend`, `bd`) es solo lectura.
- Sin secretos en git: `.env`, certificados y llaves en `.gitignore`; `gitleaks detect` limpio. No copiar secretos del legado.
- Datos personales (documento, nombre, correos, teléfono): nunca en logs ni trazas; las trazas solo llevan `clienteId` (CLI-NF3).
- E/S no bloqueante, deadlines y cancelación (ADR-007): todo recibe `ctx` y lo respeta. Multiempresa: tenant del token + RLS (ADR-005); nunca filtrar por un tenant del cuerpo.
- Efectos entre servicios solo por outbox → NATS; consumidores idempotentes (ADR-015).
- Si una decisión no está en la spec o en una ADR aceptada: detenerse y preguntar.
- Rama principal `master`. Una tarea de `tasks.md` = una rama `tarea/<spec>-<Tn>` = un PR. Commits convencionales. Sin merge sin revisión del usuario.
- Al terminar una tarea: marcar la casilla en `.specs/<spec>/tasks.md`, actualizar `trazabilidad.md`/`preguntas.md` si corresponde y este archivo si cambian comandos o convenciones.
