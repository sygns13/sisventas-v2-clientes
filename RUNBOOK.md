# Runbook — clientes

Operación del servicio `clientes` (05-clientes T9). Spec: `.specs/05-clientes/` (design §3 contratos, §4 eventos, §5.2 job
diario, §6 configuración). Comandos en PowerShell (Windows) o bash (Linux/CI), desde la raíz de este repo, salvo que se diga
otra cosa. URLs locales: API `https://app.sisventas.localhost/api/clientes`, Grafana `https://grafana.sisventas.localhost`.
Contenedor: `sisventas-v2-clientes-1` (distroless, sin shell: solo `/clientes …`).

- **Datos personales (CLI-NF3):** el documento (también un RUC 10, que contiene el DNI), el nombre, los correos y el teléfono
  no van en tickets, capturas ni logs. Para hablar de un cliente, usar su `clienteId`.
- **Códigos de salida:** `task` devuelve 201 cuando falla un comando; `task -x …` devuelve el real (tabla de §4).
- **`<uuid>` de un tenant** (= `empresas.id` de Organización):
  `task -d ../plataforma db:psql SVC=organizacion ROL=plataforma -- -c "select id, ruc, razon_social from empresas order by razon_social"`.
- **SQL de un tenant** (RLS forzada: con el rol `app` y sin `app.tenant_id` no se ve ninguna fila). Solo lectura; los cambios
  van por la API:
  `task -d ../plataforma db:psql SVC=clientes -- -c "select set_config('app.tenant_id','<uuid>',false)" -c "select id, condicion_sunat, linea_credito, credito_usado, activo, version from clientes limit 20"`.

## 1. Levantar el servicio desde cero

Requisitos: Docker, `task` (go-task), `mkcert`, `git`, PowerShell 5.1+ o pwsh, Go 1.26 (para `task build/test/e2e`).

1. Repos hermanos en una misma carpeta (compose y Taskfiles usan rutas `../`):

   ```powershell
   mkdir sisventas-v2; cd sisventas-v2
   foreach ($r in 'plataforma','libs-go','identidad','ping','organizacion','catalogo','clientes') {
     git clone "https://github.com/sygns13/sisventas-v2-$r.git" $r
   }
   ```

   `ping`, `organizacion` y `catalogo` hacen falta porque `plataforma/compose.servicios.yaml` incluye sus fragmentos.
   `contratos` solo para `task contratos:sync` y `catalogos:sync`.
2. `task -d ../plataforma setup` (una vez): `.env` con contraseñas al azar y certificado mkcert. Nada va a git. En Linux/CI
   basta `task -d ../plataforma env` y `task -d ../plataforma certs`.
3. En una máquina nueva, primero `task -d ../plataforma up` (crea las redes, R256). Luego
   `task -d ../plataforma up:clientes`: infra, observabilidad, identidad, el servicio (espera `/health/ready`) y
   `simulador-ruc`. Las migraciones corren al arrancar, con el rol `_owner`. Después de cambiar código: `task up`.
4. Semilla sintética para las e2e (idempotente): `task -d ../identidad k6 -- semilla.js`.
5. Verificar: `docker ps` muestra `sisventas-v2-clientes-1 (healthy)` y `task e2e -- -run 'TestE2E$|TestE2E_Flujo$'` pasa.

e2e por nombre: `TestE2E` (borde y ciclo de vida de un cliente con sus eventos), `TestE2E_Flujo` (vendedor: RUC → condición
por el simulador → `clientePorDocumento` en GraphQL; la que corre la CI) y `TestE2E_Snapshots` (§4; aprueba sola el *device
grant*). Borran los clientes que crean.

| Síntoma | Causa / solución |
|---|---|
| `falta plataforma/.env` | `task -d ../plataforma setup` (o `env`) |
| `network sv-internal declared as external, but could not be found` | Máquina nueva: `task -d ../plataforma up` y repetir |
| Linux: 404 o `tls: unrecognized name` por Traefik | Permisos del socket de Docker y de la llave TLS (R257): ver `../organizacion/RUNBOOK.md` §1 |
| El servicio no queda *healthy* | `/health/ready` exige BD, NATS y el JWKS del IdP (no el proveedor de RUC): `task logs`; si falta el realm, `task -d ../identidad import` |
| Reinicia con `SV_CONSULTA_URL debe ser https con SV_ENV=…` | Fuera de local falta configurar la consulta: §2 |
| `simulador-ruc: solo se admite con SV_ENV=local` | Correcto: fuera de local no se levanta |
| e2e: `no llegó a tiempo: ClienteActualizado con HABIDO` | `simulador-ruc` caído, u otra `SV_CONSULTA_*` en `../plataforma/.env`: §2 |
| e2e: `conectar como clientes_*` | Puertos de PostgreSQL sin publicar: `SV_PUBLICAR_PUERTOS=1` en `../plataforma/.env` |

## 2. Proveedor de consulta de RUC

Da la condición y el estado del contribuyente, y completa el formulario. **Nunca bloquea el registro**: sin respuesta, el
cliente queda `DESCONOCIDO` y se reintenta. No cambia el nombre ni la dirección que escribió el usuario (R393).

| Modo | Variables (`../plataforma/.env`) | Comportamiento |
|---|---|---|
| Simulador (local, por defecto) | ninguna | Datos inventados; el caso depende de los dígitos 9 y 10 del RUC (`internal/simulador`) |
| Manual (**producción hoy**, R390) | `SV_CONSULTA_PROVEEDOR=ninguno` | La condición la registra un usuario con `clientes:credito`. Prellenado y "actualizar" → 503 |
| Proveedor real | `SV_CONSULTA_PROVEEDOR=api`, `SV_CONSULTA_URL=https://…`, `SV_CONSULTA_TOKEN` y, si hace falta, `SV_CONSULTA_RPS` (2) | Formato Decolecta, solo RUC |

El compose usa `api` y el simulador si la variable falta o está vacía: en producción hay que escribir `ninguno`, o el servicio
no arranca. Aplicar un cambio: `task up`. Con `ninguno`, el log dice `sin proveedor de consulta de RUC`.

**Antes de activar un proveedor real** (aún sin contratar):
1. Confirmar precio, cuota mensual y límite por segundo. Consumo: un RUC por alta o cambio de RUC, uno por prellenado (salvo
   que esté en la caché de 24 h), uno por "actualizar" y **uno por día por cada cliente con RUC y línea de crédito**.
2. Con una cuenta real, probar un RUC que no existe: el adaptador espera un 404 o 422 en JSON cuyo mensaje mencione el RUC.
   Con otra respuesta lo tomaría como fallo y reintentaría sin fin.
3. Ver cuántos RUC esperan: con `ninguno` las consultas quedan pendientes y **al activarlo salen todas**, a `SV_CONSULTA_RPS`
   por segundo (SQL de "Consultas pendientes", abajo).
4. Poner el token solo en `.env` del servidor (secreto; nunca en git, tickets ni logs). Rotarlo: valor nuevo y `task up`.

**Fallas.** Tipos en `clientes_consulta_externa_errores_total{tipo}` y en el log `consulta de RUC fallida` (sin el RUC):

| Tipo | Causa / qué hacer |
|---|---|
| `http_401`, `http_403` | Token inválido, vencido o sin saldo: corregirlo y `task up` |
| `limite` (429) | Límite del proveedor. Se detiene lo que diga `Retry-After` (1 min si no lo dice; máximo 1 h) sin contar intentos. Si se repite, bajar `SV_CONSULTA_RPS` o ampliar la cuota |
| `tiempo`, `red`, `http_5xx` | Proveedor lento o caído. Tras 5 fallos seguidos se corta 30 s (*breaker*). Nada que hacer: se recupera solo |
| `http_404`, `respuesta` | URL mal configurada, o el proveedor cambió su formato: revisar `internal/adaptadores/consulta` |

Cada consulta fallida se reintenta en 1 min, 2, 4… hasta 6 h, sin rendirse, y **conserva la última condición conocida**: un
`NO_HABIDO` sigue bloqueado (R395). Si la caída es larga, dos salidas:
- pedir la consulta de un cliente ya: `POST /clientes/{id}/condicion-sunat/actualizar` (también borra la espera acumulada);
- registrar la condición a mano: `PUT /clientes/{id}/condicion-sunat` (`clientes:credito`, `If-Match`; queda auditada). Vale
  hasta la próxima consulta automática (R378, R398).

**Consultas pendientes**, por empresa (rol `owner`: ve todas; solo lectura):

```powershell
task -d ../plataforma db:psql SVC=clientes ROL=owner -- -c "select tenant_id, count(*) as pendientes, count(*) filter (where condicion_intentos > 0) as fallando, max(condicion_intentos) as intentos, min(condicion_consultar_en) as proxima from clientes where condicion_consultar_en is not null group by tenant_id"
```

`clientes_condicion_desconocida` cuenta los `DESCONOCIDO` de todas las empresas. No siempre baja a 0: también lo son los RUC
que no figuran y los `NO HALLADO` o `PENDIENTE` del padrón (R392, R397).

## 3. Job diario de la condición

Todos los días desde `SV_JOB_CONDICION_HORA` (`03:00`, hora de Lima) deja pendientes los clientes con RUC y línea de crédito
de todas las empresas, y borra la caché vencida. Los atiende el mismo trabajador de §2, en una sola réplica a la vez. Si el
servicio estaba caído a esa hora, corre al volver. Con `ninguno` no corre.

- **¿Corrió hoy?**
  `task -d ../plataforma db:psql SVC=clientes ROL=owner -- -c "select * from tareas_diarias"`: `condicion-sunat` con la fecha
  de hoy. En el log: `ciclo diario de la condición SUNAT programado` (solo si había clientes) y luego
  `condición SUNAT consultada`, con los totales.
- **Repetirlo el mismo día** (p. ej., tras un token vencido). Consume cuota: una consulta por cliente con crédito. Corre en
  segundos, si ya pasó la hora configurada:

  ```powershell
  task -d ../plataforma db:psql SVC=clientes ROL=owner -- -c "delete from tareas_diarias where nombre = 'condicion-sunat'"
  ```

- **Cambiar la hora:** `SV_JOB_CONDICION_HORA=HH:MM` en `../plataforma/.env` y `task up`. Un valor inválido impide arrancar.
- **Un cliente pasó a `NO_HABIDO`:** su crédito queda bloqueado de inmediato (CLI-R3) y Ventas lo recibe por
  `ClienteActualizado`. Es lo esperado. Si el dato del proveedor es erróneo, registrarlo a mano (§2).

## 4. Snapshots (`ClientesSnapshot`, ADR-015 §7)

Llevan todos los clientes de un tenant, en páginas, para que Ventas y Reportes reconstruyan su réplica. Normalmente los piden
ellos por gRPC (`SolicitarSnapshots`, `clientes:9090`, solo cuentas de servicio), y `migracion-datos` al terminar
`task clientes`. A mano, tras un incidente con un consumidor o una reparación de datos:

```powershell
task snapshots -- -tenant <uuid>       # uno o varios (-tenant repetible)
task snapshots                         # todos los tenants con algún cliente
```

Corre dentro del contenedor (`docker exec -it sisventas-v2-clientes-1 /clientes snapshots …`; en producción, así). Muestra una
URL y un código: abrirla en el navegador, iniciar sesión como **platform-admin** (TOTP) y aprobar.

| Salida | Significado | Qué hacer |
|---|---|---|
| 0 | `eventos encolados: N` (uno por página) | Nada: los publica el relay |
| 1 | Error (sesión, IdP, BD, argumentos) | Repetir es seguro: los consumidores descartan lo que no avanza de `version` |
| 3 | Un tenant no tiene clientes o no existe | No se encoló ninguno. Revisar el `<uuid>`; si es correcto, le falta "Clientes varios": §5 |

Comprobar que salieron (`pendientes` = 0 en segundos):

```powershell
task -d ../plataforma db:psql SVC=clientes ROL=relay -- -c "select count(*) as pendientes, min(creado_en) as desde from outbox where publicado_en is null"
```

Si no baja: NATS caído o un subject sin stream. Ver `task logs` y `sv_outbox_errores_total{motivo}` (`lote`, `sin_stream`);
los streams se recrean con `task -d ../plataforma nats:streams`. No se pierde nada: el outbox conserva los eventos y el relay
sigue solo.

## 5. Eventos consumidos y DLQ

| Consumidor (stream) | Efecto | Si falta |
|---|---|---|
| `clientes-organizacion` (`ORGANIZACION`) | `EmpresaRegistrada` → crea "Clientes varios" | GraphQL `clientesVarios` responde `NOT_FOUND` y no se puede vender sin documento |
| `clientes-caja` (`CAJA`) | `SaldoClienteActualizado` → crédito usado | El disponible queda viejo. Aún sin productor real (`10`) |

Un evento que falla 5 veces, o uno inválido al primer intento (en Caja también un cliente que no existe, R384), va a
`sv.dlq.<consumidor>` (stream `DLQ`, 90 días) y dispara la alerta "Eventos en la DLQ". En `../plataforma` (bash; usa el usuario
`admin` de NATS):

```bash
natssh() { docker compose --env-file versions.env --env-file .env --profile infra --profile nats-init run --rm --no-deps -T --entrypoint sh nats-init -c "$1"; }
natssh 'nats consumer info ORGANIZACION clientes-organizacion'      # pendientes y reentregas
natssh 'nats stream get DLQ -S sv.dlq.clientes-organizacion'        # último mensaje: su número (DLQ#n), Sv-Dlq-Motivo y Sv-Dlq-Subject
```

Corregida la causa (normalmente, desplegar un arreglo), **reenviar** el evento: aquí ningún snapshot lo reemplaza. Es seguro
repetirlo: conserva su id y cada consumidor descarta lo que ya aplicó. `<n>` es el número del mensaje en la DLQ y el destino,
su `Sv-Dlq-Subject`:

```bash
natssh 'nats stream get DLQ <n> --json | jq -r .data | base64 -d | nats pub --force-stdin sv.organizacion.empresa_registrada.v1'
```

Un saldo de Caja viejo no hace retroceder el crédito usado: se descarta por `version` (R385). `SaldosClienteSnapshot` aún no se
consume (P-CLI-08).

## 6. Crédito

- `bloqueado`, `disponible` y `motivoBloqueo` se calculan (CLI-R3). Motivos, en orden: `NO_HABIDO` (§3), `BLOQUEO_MANUAL`
  (alguien lo bloqueó) y `SIN_LINEA` (línea 0: solo contado).
- **Quién cambió la línea, el bloqueo o la condición a mano:** `auditoria_credito`, con el SQL de un tenant:
  `select creado_en, actor, accion, antes, despues from auditoria_credito where cliente_id = '<uuid>' order by creado_en desc`.
  `accion`: `MODIFICAR_CREDITO` o `REGISTRAR_CONDICION`; `actor`: `sub` del usuario en Keycloak. Las consultas automáticas y el
  crédito usado no se auditan.

## 7. Recargar la migración del legado (solo local, R18)

Desde `../migracion-datos` (detalle en su README): `task organizacion` y `task clientes -- --verificar`. Es idempotente, pero
**devuelve los valores del legado**, también en un documento ya corregido a mano (R411). Los clientes con documento inválido o
sin nombre llegan inactivos y salen en el informe: se corrigen por la API y luego se activan (R381, R409). Si cambiaron los
`tenant_id` (tras su `task test:integracion`): `task clientes:vaciar` lista lo que borraría y `task clientes:vaciar -- --si` lo
borra, también los clientes creados a mano en esas empresas.

## 8. Diagnóstico rápido

- Logs: `task logs` (los sigue) o `docker logs --since 5m sisventas-v2-clientes-1`. JSON; con el `trace_id` se busca la traza
  en Grafana → Tempo.
- Salud: `docker inspect --format '{{.State.Health.Status}}' sisventas-v2-clientes-1`.
- Métricas (Grafana → Explore → Prometheus, `service_name="clientes"`):

| Métrica | Para qué |
|---|---|
| `clientes_busqueda_duracion_seconds_*` (`tipo` = `texto`, `documento`) | CLI-NF1: p95 < 100 ms y < 30 ms con 50 000 clientes. La búsqueda recorre los clientes del tenant: medir de nuevo si uno pasa de 50 000 (R399) |
| `clientes_consulta_externa_duracion_seconds_*` (`resultado`), `clientes_consulta_externa_errores_total` (`tipo`; no existe hasta el primer error) | §2. Sin alerta: mientras producción use `ninguno` no hay consultas |
| `clientes_condicion_desconocida` | §2 |
| `sv_outbox_latencia_seconds_*`, `sv_outbox_errores_total` | §4 |
| `sv_eventos_dlq_total` | §5 |
| `http_server_request_duration_seconds_*`, `rpc_server_call_duration_seconds_*` | REST, GraphQL y gRPC |

- Errores esperables de la API: 403 (cambiar el documento de un cliente con línea de crédito exige `clientes:credito`, R380),
  412 (`If-Match` viejo: volver a leer), 422 (validación por campo; un documento repetido trae el `clienteId` existente) y 503
  (sin proveedor, §2).
- GraphQL (sin ruta en Traefik hasta `13` T3): `POST http://clientes:8080/graphql` desde `sv-internal` con un token de usuario,
  como `TestE2E_Flujo`.
