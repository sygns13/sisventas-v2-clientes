-- Lecturas del subgrafo GraphQL y del gRPC interno (05-clientes T7). RLS filtra por tenant. Las que devuelven
-- clientes traen las mismas columnas y en el mismo orden que ClienteParaActualizar (queries/clientes.sql).

-- name: BuscarClientes :one
-- Todas las palabras, en cualquier parte del número o del nombre, sin distinguir mayúsculas ni tildes (R347). Una
-- sola pasada por los clientes del tenant: total e ids de la página, en orden. Orden: número exacto, número que
-- empieza igual, nombre que empieza igual y el resto, por nombre. Sin texto, por nombre.
-- El nombre normalizado sale de texto_busqueda ("numero nombre"): normalizarlo por fila costaría más que buscar.
WITH q AS MATERIALIZED (
  SELECT normalizar_busqueda(@texto::text) AS texto
), hallados AS MATERIALIZED (
  SELECT c.id, c.nombre,
         CASE WHEN q.texto = '' OR lower(c.numero_documento) = q.texto THEN 0
              WHEN starts_with(c.texto_busqueda, q.texto) THEN 1
              WHEN starts_with(substr(c.texto_busqueda, length(c.numero_documento) + 2), q.texto) THEN 2
              ELSE 3 END AS rango
    FROM clientes c, q
   WHERE c.texto_busqueda LIKE ALL ((SELECT patrones_busqueda(@palabras::text[]))::text[])
     AND (sqlc.narg('activo')::boolean IS NULL OR c.activo = sqlc.narg('activo')::boolean)
)
SELECT (SELECT count(*) FROM hallados) AS total,
       ARRAY(SELECT h.id FROM hallados h ORDER BY h.rango, h.nombre, h.id LIMIT @limite::integer OFFSET @desde::bigint)::uuid[] AS ids;

-- name: ClientesPorIds :many
SELECT id, tipo_documento, numero_documento, nombre, nombre_comercial, direccion, ubigeo, correos, telefono,
       es_clientes_varios, condicion_sunat, estado_contribuyente, condicion_consultada_en, condicion_fuente,
       condicion_consultar_en, condicion_intentos, linea_credito, credito_bloqueado, credito_usado, credito_usado_version, activo, version
  FROM clientes
 WHERE id = ANY(@ids::uuid[]);

-- name: ClientesVarios :one
SELECT id, tipo_documento, numero_documento, nombre, nombre_comercial, direccion, ubigeo, correos, telefono,
       es_clientes_varios, condicion_sunat, estado_contribuyente, condicion_consultada_en, condicion_fuente,
       condicion_consultar_en, condicion_intentos, linea_credito, credito_bloqueado, credito_usado, credito_usado_version, activo, version
  FROM clientes
 WHERE es_clientes_varios;

-- name: ClientesDesde :many
-- Página por clave: los que siguen a desde (uuid nulo = desde el principio), activos o no.
SELECT id, tipo_documento, numero_documento, nombre, nombre_comercial, direccion, ubigeo, correos, telefono,
       es_clientes_varios, condicion_sunat, estado_contribuyente, condicion_consultada_en, condicion_fuente,
       condicion_consultar_en, condicion_intentos, linea_credito, credito_bloqueado, credito_usado, credito_usado_version, activo, version
  FROM clientes
 WHERE id > @desde
 ORDER BY id
 LIMIT @limite;

-- name: TodosLosTiposDocumento :many
-- También los inactivos: un cliente conserva el suyo.
SELECT codigo, abreviatura, descripcion, longitud_min, longitud_max, solo_digitos
  FROM tipos_documento_identidad
 ORDER BY codigo;

-- name: Tenants :many
-- Todos los tenants con algún cliente (SECURITY DEFINER, 00004).
SELECT clientes_tenants()::uuid AS id;
