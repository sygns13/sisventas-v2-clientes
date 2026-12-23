# sisventas-v2 · clientes

Servicio Go dueño del adquirente (spec `05-clientes`): identidad tributaria y contacto, condición SUNAT, línea de
crédito y "Clientes varios". Saldo por cobrar: `10`; validación del crédito al vender: `09`.
Generado desde `plataforma/templates/go-service`.

```
task -d ../plataforma up:clientes   # infra + identidad + servicio
task test                           # unitarias
task test:integracion               # HTTP, consumidor, esquema y RLS (Testcontainers)
task e2e                            # por Traefik: alta, modificación, desactivación y eventos
task catalogos:sync                 # copia ../contratos/catalogos y regenera la migración de datos
task contratos:sync                 # copia los JSON Schema de eventos de ../contratos
```

API: `https://app.sisventas.localhost/api/clientes` (contrato en `contratos/openapi/clientes.v1.yaml`; crédito en T5, condición SUNAT en T6).
Guía de desarrollo: [CLAUDE.md](CLAUDE.md).
