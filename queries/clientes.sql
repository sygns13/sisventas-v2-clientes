-- Clientes (05-clientes T4). RLS filtra por tenant: ninguna consulta recibe el tenant salvo las altas.
-- Las dos lecturas devuelven las mismas columnas en el mismo orden: el adaptador convierte una fila en la otra.

-- name: ClienteParaActualizar :one
SELECT id, tipo_documento, numero_documento, nombre, nombre_comercial, direccion, ubigeo, correos, telefono,
       es_clientes_varios, condicion_sunat, estado_contribuyente, condicion_consultada_en, condicion_fuente,
       linea_credito, credito_bloqueado, credito_usado, activo, version
  FROM clientes
 WHERE id = $1
   FOR UPDATE;

-- name: ClientePorDocumento :one
SELECT id, tipo_documento, numero_documento, nombre, nombre_comercial, direccion, ubigeo, correos, telefono,
       es_clientes_varios, condicion_sunat, estado_contribuyente, condicion_consultada_en, condicion_fuente,
       linea_credito, credito_bloqueado, credito_usado, activo, version
  FROM clientes
 WHERE tipo_documento = $1 AND numero_documento = $2;

-- name: InsertarCliente :exec
INSERT INTO clientes (id, tenant_id, tipo_documento, numero_documento, nombre, nombre_comercial, direccion, ubigeo,
                      correos, telefono, condicion_sunat, creado_por, actualizado_por)
VALUES (@id, @tenant_id, @tipo_documento, @numero_documento, @nombre, @nombre_comercial, @direccion, @ubigeo,
        @correos, @telefono, @condicion_sunat, @actor, @actor);

-- name: InsertarClientesVarios :execrows
-- Uno por tenant (CLI-R4): si ya existe, 0 filas.
INSERT INTO clientes (id, tenant_id, tipo_documento, numero_documento, nombre, condicion_sunat, es_clientes_varios,
                      creado_por, actualizado_por)
VALUES (@id, @tenant_id, @tipo_documento, @numero_documento, @nombre, @condicion_sunat, true, @actor, @actor)
ON CONFLICT (tenant_id) WHERE es_clientes_varios DO NOTHING;

-- name: GuardarCliente :execrows
-- Sin el crédito (T5): solo datos, condición, estado y versión.
UPDATE clientes
   SET tipo_documento = @tipo_documento, numero_documento = @numero_documento, nombre = @nombre,
       nombre_comercial = @nombre_comercial, direccion = @direccion, ubigeo = @ubigeo, correos = @correos,
       telefono = @telefono, condicion_sunat = @condicion_sunat, estado_contribuyente = @estado_contribuyente,
       condicion_consultada_en = @condicion_consultada_en, condicion_fuente = @condicion_fuente,
       activo = @activo, version = @version, actualizado_en = now(), actualizado_por = @actor
 WHERE id = @id;
