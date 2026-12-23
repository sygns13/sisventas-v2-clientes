-- Esquema de Clientes (05-clientes design §2; ADR-005, ADR-012, ADR-013).
-- Las tablas de plataforma (outbox, inbox, idempotencia, plataforma.habilitar_rls) las
-- aplica antes datos.Migrate desde libs-go (historial aparte).
-- El rol _app recibe DML en todas las tablas por los privilegios por defecto del owner:
-- al final se recortan el catálogo SUNAT (solo lectura) y la auditoría (solo alta).

-- +goose Up

-- Extensiones "trusted": las crea el owner de la database.
CREATE EXTENSION IF NOT EXISTS pg_trgm;
CREATE EXTENSION IF NOT EXISTS unaccent;

-- unaccent() es STABLE (depende del diccionario): con el diccionario fijo se puede usar en
-- la columna generada clientes.busqueda (como en catalogo).
-- +goose StatementBegin
CREATE FUNCTION unaccent_inmutable(texto text) RETURNS text
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE
AS $fn$ SELECT public.unaccent('public.unaccent'::regdictionary, texto) $fn$;
-- +goose StatementEnd

-- ---------------------------------------------------------------- globales (sin tenant_id ni RLS)
-- SUNAT catálogo 06, igual que en organizacion. Datos: contratos/catalogos (copia en catalogos/), 00002.
CREATE TABLE tipos_documento_identidad (
  codigo       text PRIMARY KEY CHECK (codigo ~ '^[0-9A-Z]$'),
  abreviatura  text NOT NULL,
  descripcion  text NOT NULL,
  longitud_min smallint CHECK (longitud_min > 0),
  longitud_max smallint CHECK (longitud_max > 0),
  solo_digitos boolean NOT NULL,
  activo       boolean NOT NULL DEFAULT true,
  CHECK (longitud_min IS NULL OR longitud_max IS NULL OR longitud_min <= longitud_max)
);

-- Datos públicos del padrón; TTL de 24 h en la aplicación (CLI-NF2, T6).
CREATE TABLE cache_contribuyente (
  ruc           char(11) PRIMARY KEY CHECK (ruc ~ '^[0-9]{11}$'),
  datos         jsonb NOT NULL,
  consultado_en timestamptz NOT NULL
);

-- ---------------------------------------------------------------- clientes
-- El formato del número (CLI-R2) no se valida aquí: la migración carga los inválidos del legado
-- como inactivos (design §7) y "Clientes varios" lleva el número "-" (R370).
CREATE TABLE clientes (
  id                     uuid PRIMARY KEY,
  tenant_id              uuid NOT NULL,
  tipo_documento         text NOT NULL REFERENCES tipos_documento_identidad (codigo),
  numero_documento       text NOT NULL CHECK (numero_documento <> ''),
  nombre                 text NOT NULL CHECK (nombre <> ''),
  nombre_comercial       text,
  direccion              text,
  ubigeo                 char(6) CHECK (ubigeo ~ '^[0-9]{6}$'),          -- solo formato: la tabla INEI es de 03
  correos                text[] NOT NULL DEFAULT '{}' CHECK (cardinality(correos) <= 3),
  telefono               text,
  es_clientes_varios     boolean NOT NULL DEFAULT false,
  condicion_sunat        text NOT NULL DEFAULT 'DESCONOCIDO'
                         CHECK (condicion_sunat IN ('HABIDO', 'NO_HABIDO', 'NO_APLICA', 'DESCONOCIDO')),
  estado_contribuyente   text,
  condicion_consultada_en timestamptz,
  condicion_fuente       text CHECK (condicion_fuente IN ('API', 'MANUAL')),
  linea_credito          numeric(18,2) NOT NULL DEFAULT 0 CHECK (linea_credito >= 0),
  credito_bloqueado      boolean NOT NULL DEFAULT false,                 -- bloqueo manual; NO_HABIDO se deriva (CLI-R3)
  credito_usado          numeric(18,2) NOT NULL DEFAULT 0,               -- proyección de SaldoClienteActualizado
  credito_usado_version  bigint NOT NULL DEFAULT 0,                      -- descarta eventos viejos
  activo                 boolean NOT NULL DEFAULT true,
  version                integer NOT NULL DEFAULT 1,                     -- concurrencia optimista (ETag)
  legacy_id              integer,
  creado_en              timestamptz NOT NULL DEFAULT now(),
  actualizado_en         timestamptz NOT NULL DEFAULT now(),
  creado_por             text,
  actualizado_por        text,
  busqueda               tsvector
    GENERATED ALWAYS AS (to_tsvector('simple'::regconfig, unaccent_inmutable(numero_documento || ' ' || nombre))) STORED,
  UNIQUE (tenant_id, id),                                                -- destino de FK compuestas
  UNIQUE (tenant_id, legacy_id),
  CONSTRAINT clientes_documento UNIQUE (tenant_id, tipo_documento, numero_documento),   -- CLI-R1, activos o no
  -- H-CLI-03: la condición solo existe para el RUC (tipo 6).
  CONSTRAINT clientes_condicion_sin_ruc CHECK (tipo_documento = '6' OR condicion_sunat = 'NO_APLICA'),
  -- CLI-R4, R370: documento fijo, activo y sin crédito.
  CONSTRAINT clientes_varios_inmutable CHECK (NOT es_clientes_varios OR
    (tipo_documento = '0' AND numero_documento = '-' AND activo AND linea_credito = 0 AND NOT credito_bloqueado))
);
CREATE UNIQUE INDEX un_clientes_varios ON clientes (tenant_id) WHERE es_clientes_varios;
CREATE INDEX clientes_busqueda ON clientes USING gin (busqueda);
CREATE INDEX clientes_nombre_trgm ON clientes USING gin (nombre gin_trgm_ops);
SELECT plataforma.habilitar_rls('clientes');

-- ---------------------------------------------------------------- auditoría de crédito y condición manual: solo alta
CREATE TABLE auditoria_credito (
  id         uuid PRIMARY KEY,
  tenant_id  uuid NOT NULL,
  cliente_id uuid NOT NULL,
  actor      text NOT NULL,
  accion     text NOT NULL,
  antes      jsonb,
  despues    jsonb,
  trace_id   text,
  creado_en  timestamptz NOT NULL DEFAULT now(),
  FOREIGN KEY (tenant_id, cliente_id) REFERENCES clientes (tenant_id, id)   -- nunca un cliente de otra empresa (R318)
);
CREATE INDEX auditoria_credito_cliente ON auditoria_credito (tenant_id, cliente_id, creado_en);
SELECT plataforma.habilitar_rls('auditoria_credito');

-- ---------------------------------------------------------------- privilegios
-- +goose StatementBegin
DO $$
DECLARE
  app text := current_database() || '_app';
BEGIN
  EXECUTE format('REVOKE INSERT, UPDATE, DELETE, TRUNCATE ON tipos_documento_identidad FROM %I', app);
  EXECUTE format('REVOKE UPDATE, DELETE, TRUNCATE ON auditoria_credito FROM %I', app);
END
$$;
-- +goose StatementEnd

-- +goose Down
DROP TABLE auditoria_credito;
DROP TABLE clientes;
DROP TABLE cache_contribuyente;
DROP TABLE tipos_documento_identidad;
DROP FUNCTION unaccent_inmutable(text);
DROP EXTENSION IF EXISTS unaccent;
DROP EXTENSION IF EXISTS pg_trgm;
