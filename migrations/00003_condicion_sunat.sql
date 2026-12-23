-- Consulta de la condición SUNAT en segundo plano (05-clientes T6, H-CLI-03, design §5).
-- La cola son dos columnas de clientes: sobrevive a un reinicio y se actualiza en la misma transacción que el
-- cliente. La llenan el alta y el cambio de documento con RUC, "actualizar condición" y el ciclo diario.

-- +goose Up
ALTER TABLE clientes
  ADD COLUMN condicion_consultar_en timestamptz,                          -- NULL = sin consulta pendiente
  ADD COLUMN condicion_intentos     smallint NOT NULL DEFAULT 0 CHECK (condicion_intentos >= 0),   -- fallidos seguidos
  ADD CONSTRAINT clientes_consulta_sin_ruc CHECK (tipo_documento = '6' OR condicion_consultar_en IS NULL);

-- Los RUC registrados antes de esta tarea (T4, T5) quedan pendientes. RLS está forzada también para el owner:
-- se suspende solo dentro de esta transacción.
ALTER TABLE clientes NO FORCE ROW LEVEL SECURITY;
UPDATE clientes SET condicion_consultar_en = now()
 WHERE tipo_documento = '6' AND condicion_sunat = 'DESCONOCIDO' AND condicion_consultada_en IS NULL;
ALTER TABLE clientes FORCE ROW LEVEL SECURITY;

CREATE INDEX clientes_consulta_pendiente ON clientes (condicion_consultar_en) WHERE condicion_consultar_en IS NOT NULL;
CREATE INDEX clientes_ruc_con_credito ON clientes (tenant_id) WHERE tipo_documento = '6' AND linea_credito > 0;
CREATE INDEX clientes_condicion_desconocida ON clientes (tenant_id) WHERE condicion_sunat = 'DESCONOCIDO';

-- El trabajador recorre todas las empresas, y RLS deja ver a clientes_app solo la fijada. Estas funciones corren
-- como el owner (SECURITY DEFINER) y devuelven solo ids de tenant o un conteo (como catalogo_tenants()). La
-- política le deja leer la tabla al owner (como dueño ya podía desactivar RLS: no gana privilegios).
-- +goose StatementBegin
DO $$
BEGIN
  EXECUTE format('CREATE POLICY lectura_owner ON clientes FOR SELECT TO %I USING (true)', current_user);
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION clientes_tenants_por_consultar(hasta timestamptz) RETURNS SETOF uuid
LANGUAGE sql STABLE SECURITY DEFINER
SET search_path = pg_catalog, public
AS $fn$
  SELECT tenant_id FROM public.clientes WHERE condicion_consultar_en <= hasta GROUP BY tenant_id ORDER BY min(condicion_consultar_en)
$fn$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION clientes_tenants_con_credito() RETURNS SETOF uuid
LANGUAGE sql STABLE SECURITY DEFINER
SET search_path = pg_catalog, public
AS $fn$
  SELECT DISTINCT tenant_id FROM public.clientes WHERE tipo_documento = '6' AND linea_credito > 0 ORDER BY 1
$fn$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION clientes_total_desconocida() RETURNS bigint
LANGUAGE sql STABLE SECURITY DEFINER
SET search_path = pg_catalog, public
AS $fn$
  SELECT count(*) FROM public.clientes WHERE condicion_sunat = 'DESCONOCIDO'
$fn$;
-- +goose StatementEnd
REVOKE ALL ON FUNCTION clientes_tenants_por_consultar(timestamptz), clientes_tenants_con_credito(),
  clientes_total_desconocida() FROM PUBLIC;

-- Último día en que se hizo una tarea diaria (global, sin tenant_id ni RLS): una sola vez al día, aunque haya
-- varias réplicas, y se recupera si el servicio estaba caído a la hora programada.
CREATE TABLE tareas_diarias (
  nombre     text PRIMARY KEY,
  ultimo_dia date NOT NULL
);

-- +goose StatementBegin
DO $$
BEGIN
  EXECUTE format('GRANT EXECUTE ON FUNCTION clientes_tenants_por_consultar(timestamptz), clientes_tenants_con_credito(), clientes_total_desconocida() TO %I',
    current_database() || '_app');
END
$$;
-- +goose StatementEnd

-- +goose Down
DROP TABLE tareas_diarias;
DROP FUNCTION clientes_total_desconocida();
DROP FUNCTION clientes_tenants_con_credito();
DROP FUNCTION clientes_tenants_por_consultar(timestamptz);
DROP POLICY lectura_owner ON clientes;
DROP INDEX clientes_condicion_desconocida;
DROP INDEX clientes_ruc_con_credito;
DROP INDEX clientes_consulta_pendiente;
ALTER TABLE clientes DROP CONSTRAINT clientes_consulta_sin_ruc, DROP COLUMN condicion_intentos, DROP COLUMN condicion_consultar_en;
