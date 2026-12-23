# sisventas-v2 · clientes

Servicio Go dueño del adquirente (spec `05-clientes`): identidad tributaria y contacto, condición SUNAT, línea de
crédito y "Clientes varios". Saldo por cobrar: `10`; validación del crédito al vender: `09`.
Generado desde `plataforma/templates/go-service`.

```
task -d ../plataforma up:clientes   # infra + identidad + servicio
task test                           # unitarias
task test:integracion               # esquema, RLS, privilegios y catálogo 06 (Testcontainers)
task e2e                            # borde (401), token real → servicio, catálogo cargado
task catalogos:sync                 # copia ../contratos/catalogos y regenera la migración de datos
```

API: `https://app.sisventas.localhost/api/clientes` (contrato en `contratos/openapi/clientes.v1.yaml`; endpoints desde T4).
Guía de desarrollo: [CLAUDE.md](CLAUDE.md).
