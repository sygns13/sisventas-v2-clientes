-- Clientes (05-clientes T4). RLS filtra por tenant: ninguna consulta recibe el tenant salvo las altas.
-- Las dos lecturas devuelven las mismas columnas en el mismo orden: el adaptador convierte una fila en la otra.

-- name: ClienteParaActualizar :one
SELECT id, tipo_documento, numero_documento, nombre, nombre_comercial, direccion, ubigeo, correos, telefono,
       es_clientes_varios, condicion_sunat, estado_contribuyente, condicion_consultada_en, condicion_fuente,
       condicion_consultar_en, condicion_intentos, linea_credito, credito_bloqueado, credito_usado, credito_usado_version, activo, version
  FROM clientes
 WHERE id = $1
   FOR UPDATE;

-- name: ClientePorDocumento :one
SELECT id, tipo_documento, numero_documento, nombre, nombre_comercial, direccion, ubigeo, correos, telefono,
       es_clientes_varios, condicion_sunat, estado_contribuyente, condicion_consultada_en, condicion_fuente,
       condicion_consultar_en, condicion_intentos, linea_credito, credito_bloqueado, credito_usado, credito_usado_version, activo, version
  FROM clientes
 WHERE tipo_documento = $1 AND numero_documento = $2;

-- name: InsertarCliente :exec
INSERT INTO clientes (id, tenant_id, tipo_documento, numero_documento, nombre, nombre_comercial, direccion, ubigeo,
                      correos, telefono, condicion_sunat, estado_contribuyente, condicion_consultada_en, condicion_fuente,
                      condicion_consultar_en, creado_por, actualizado_por)
VALUES (@id, @tenant_id, @tipo_documento, @numero_documento, @nombre, @nombre_comercial, @direccion, @ubigeo,
        @correos, @telefono, @condicion_sunat, @estado_contribuyente, @condicion_consultada_en, @condicion_fuente,
        @condicion_consultar_en, @actor, @actor);

-- name: InsertarClientesVarios :execrows
-- Uno por tenant (CLI-R4): si ya existe, 0 filas.
INSERT INTO clientes (id, tenant_id, tipo_documento, numero_documento, nombre, condicion_sunat, es_clientes_varios,
                      creado_por, actualizado_por)
VALUES (@id, @tenant_id, @tipo_documento, @numero_documento, @nombre, @condicion_sunat, true, @actor, @actor)
ON CONFLICT (tenant_id) WHERE es_clientes_varios DO NOTHING;

-- name: GuardarCliente :execrows
-- Sin el crédito: solo datos, condición (con su consulta pendiente), estado y versión.
UPDATE clientes
   SET tipo_documento = @tipo_documento, numero_documento = @numero_documento, nombre = @nombre,
       nombre_comercial = @nombre_comercial, direccion = @direccion, ubigeo = @ubigeo, correos = @correos,
       telefono = @telefono, condicion_sunat = @condicion_sunat, estado_contribuyente = @estado_contribuyente,
       condicion_consultada_en = @condicion_consultada_en, condicion_fuente = @condicion_fuente,
       condicion_consultar_en = @condicion_consultar_en, condicion_intentos = @condicion_intentos,
       activo = @activo, version = @version, actualizado_en = now(), actualizado_por = @actor
 WHERE id = @id;

-- name: GuardarCredito :execrows
UPDATE clientes
   SET linea_credito = @linea_credito, credito_bloqueado = @credito_bloqueado, version = @version,
       actualizado_en = now(), actualizado_por = @actor
 WHERE id = @id;

-- name: GuardarSaldo :execrows
-- Proyección de Caja: actualizado_en/_por siguen siendo del último usuario que modificó el cliente.
UPDATE clientes
   SET credito_usado = @credito_usado, credito_usado_version = @credito_usado_version, version = @version
 WHERE id = @id;
