# sisventas-v2 · clientes

Servicio Go de la v2 de Sistema de Ventas, generado desde `plataforma/templates/go-service`.

```
task up      # (antes: task up en ../plataforma)
task test    # unitarias
task e2e     # Traefik → servicio → outbox → NATS → consumidor + traza en Tempo
```

API: `https://app.sisventas.localhost/api/clientes` (contrato en `contratos/openapi/clientes.v1.yaml`).
Guía de desarrollo: [CLAUDE.md](CLAUDE.md).
