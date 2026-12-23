-- Walking skeleton (01-plataforma T7). Las tablas de plataforma (outbox, inbox,
-- idempotencia) las aplica antes datos.Migrate (libs-go).
-- Convención: tenant_id NOT NULL, clave que incluye tenant_id y RLS forzada (ADR-005).

-- +goose Up
CREATE TABLE pings (
  tenant_id     uuid NOT NULL,
  id            uuid NOT NULL,
  mensaje       text NOT NULL CHECK (char_length(mensaje) BETWEEN 1 AND 200),
  registrado_en timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, id)
);
SELECT plataforma.habilitar_rls('pings');

-- Efecto del consumidor de PingRegistrado: pings procesados por tenant.
CREATE TABLE contadores (
  tenant_id uuid PRIMARY KEY,
  total     bigint NOT NULL
);
SELECT plataforma.habilitar_rls('contadores');

-- +goose Down
DROP TABLE contadores;
DROP TABLE pings;
