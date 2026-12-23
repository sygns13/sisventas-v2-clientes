# sisventas-v2 · clientes

Servicio Go dueño del adquirente (spec `05-clientes`): identidad tributaria y contacto, condición SUNAT, línea de
crédito y "Clientes varios". Saldo por cobrar: `10`; validación del crédito al vender: `09`.
Generado desde `plataforma/templates/go-service`.

```
task -d ../plataforma up:clientes   # infra + identidad + servicio
task test                           # unitarias
task test:integracion               # HTTP, GraphQL, gRPC, p95, federación, esquema y RLS (Testcontainers)
task e2e                            # contra el stack (requiere la semilla: task -d ../identidad k6 -- semilla.js)
task snapshots                      # encola ClientesSnapshot (sesión platform-admin)
task catalogos:sync                 # copia ../contratos/catalogos y regenera la migración de datos
task contratos:sync                 # copia de ../contratos: eventos, SDL de GraphQL y proto
```

API: `https://app.sisventas.localhost/api/clientes` (contrato en `contratos/openapi/clientes.v1.yaml`).
Lecturas: subgrafo GraphQL en `POST /graphql`, solo para el router (`contratos/graphql/clientes.graphql`).
gRPC interno: `clientes:9090` en `sv-internal`, solo cuentas de servicio (`contratos/proto/sv/clientes/v1`): clientes y `ClientesSnapshot`.
Consulta de RUC: en local, el simulador (`simulador-ruc`); en producción, `SV_CONSULTA_PROVEEDOR=ninguno` (registro manual)
o la API del proveedor, con el token solo en el entorno.
Operación: [RUNBOOK.md](RUNBOOK.md). Guía de desarrollo: [CLAUDE.md](CLAUDE.md). CI: la e2e con el compose completo corre
solo en `master` (o a mano con *Run workflow*).
