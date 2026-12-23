-- Búsqueda de clientes y lista de tenants para los snapshots (05-clientes T7, H-CLI-05, H-CLI-06).
-- Reemplaza la columna tsvector y los índices GIN de 00001: con RLS, PostgreSQL no usa un índice cuyo operador
-- no es leakproof (@@ y LIKE no lo son). Primero filtra por tenant y luego recorre sus filas, así que los GIN
-- solo encarecían las escrituras (como en catalogo, R346). Medido con 50 000 clientes por tenant: TestGraphQL_P95.

-- +goose Up
ALTER TABLE clientes DROP COLUMN busqueda;             -- y con ella clientes_busqueda
DROP INDEX clientes_nombre_trgm;

-- Minúsculas y sin tildes. La misma función normaliza lo guardado y lo buscado.
-- +goose StatementBegin
CREATE FUNCTION normalizar_busqueda(texto text) RETURNS text
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE
AS $fn$ SELECT lower(public.unaccent_inmutable(texto)) $fn$;
-- +goose StatementEnd

-- Un patrón LIKE "%palabra%" por palabra, con los comodines escapados. Sin palabras: '{}', y LIKE ALL da true.
-- +goose StatementBegin
CREATE FUNCTION patrones_busqueda(palabras text[]) RETURNS text[]
LANGUAGE sql IMMUTABLE PARALLEL SAFE
AS $fn$
  SELECT coalesce(array_agg('%' || regexp_replace(public.normalizar_busqueda(p), '([\\%_])', '\\\1', 'g') || '%'), '{}')
    FROM unnest(palabras) AS p
$fn$;
-- +goose StatementEnd

ALTER TABLE clientes ADD COLUMN texto_busqueda text NOT NULL
  GENERATED ALWAYS AS (normalizar_busqueda(numero_documento || ' ' || nombre)) STORED;

-- Clientes no tiene tabla de empresas: un tenant es quien tiene algún cliente (al menos "Clientes varios", que
-- crea EmpresaRegistrada). Corre como el owner (política lectura_owner de 00003) y devuelve solo ids.
-- +goose StatementBegin
CREATE FUNCTION clientes_tenants() RETURNS SETOF uuid
LANGUAGE sql STABLE SECURITY DEFINER
SET search_path = pg_catalog, public
AS $fn$ SELECT DISTINCT tenant_id FROM public.clientes ORDER BY 1 $fn$;
-- +goose StatementEnd
REVOKE ALL ON FUNCTION clientes_tenants() FROM PUBLIC;

-- +goose StatementBegin
DO $$
BEGIN
  EXECUTE format('GRANT EXECUTE ON FUNCTION clientes_tenants() TO %I', current_database() || '_app');
END
$$;
-- +goose StatementEnd

-- +goose Down
DROP FUNCTION clientes_tenants();
ALTER TABLE clientes DROP COLUMN texto_busqueda;
DROP FUNCTION patrones_busqueda(text[]);
DROP FUNCTION normalizar_busqueda(text);
ALTER TABLE clientes ADD COLUMN busqueda tsvector
  GENERATED ALWAYS AS (to_tsvector('simple'::regconfig, unaccent_inmutable(numero_documento || ' ' || nombre))) STORED;
CREATE INDEX clientes_busqueda ON clientes USING gin (busqueda);
CREATE INDEX clientes_nombre_trgm ON clientes USING gin (nombre gin_trgm_ops);
