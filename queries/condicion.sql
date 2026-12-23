-- Condición SUNAT (05-clientes T6, H-CLI-03). GuardarCondicion, ConsultasPendientes y ProgramarConsultas corren en
-- una transacción del tenant (RLS filtra); el resto es global.

-- name: GuardarCondicion :execrows
-- Resultado de una consulta: actualizado_en/_por siguen siendo del último usuario que modificó el cliente.
UPDATE clientes
   SET condicion_sunat = @condicion_sunat, estado_contribuyente = @estado_contribuyente,
       condicion_consultada_en = @condicion_consultada_en, condicion_fuente = @condicion_fuente,
       condicion_consultar_en = @condicion_consultar_en, condicion_intentos = @condicion_intentos, version = @version
 WHERE id = @id;

-- name: ConsultasPendientes :many
SELECT id, numero_documento
  FROM clientes
 WHERE condicion_consultar_en <= @hasta::timestamptz
 ORDER BY condicion_consultar_en, id
 LIMIT @limite;

-- name: ProgramarConsultas :execrows
-- Ciclo diario: los RUC con línea de crédito que no tengan ya una consulta pendiente.
UPDATE clientes
   SET condicion_consultar_en = @en, condicion_intentos = 0
 WHERE tipo_documento = '6' AND linea_credito > 0 AND condicion_consultar_en IS NULL;

-- name: TenantsPorConsultar :many
SELECT clientes_tenants_por_consultar(@hasta::timestamptz)::uuid AS id;

-- name: TenantsConCredito :many
SELECT clientes_tenants_con_credito()::uuid AS id;

-- name: TotalDesconocida :one
SELECT clientes_total_desconocida()::bigint AS total;

-- name: ContribuyenteEnCache :one
SELECT datos, consultado_en FROM cache_contribuyente WHERE ruc = @ruc AND consultado_en > @desde;

-- name: GuardarContribuyente :exec
INSERT INTO cache_contribuyente (ruc, datos, consultado_en) VALUES (@ruc, @datos, @consultado_en)
ON CONFLICT (ruc) DO UPDATE SET datos = excluded.datos, consultado_en = excluded.consultado_en
 WHERE cache_contribuyente.consultado_en < excluded.consultado_en;

-- name: PurgarCache :execrows
DELETE FROM cache_contribuyente WHERE consultado_en < @antes;

-- name: TareaHecha :one
SELECT EXISTS (SELECT 1 FROM tareas_diarias WHERE nombre = @nombre AND ultimo_dia >= @dia::date);

-- name: MarcarTarea :exec
INSERT INTO tareas_diarias (nombre, ultimo_dia) VALUES (@nombre, @dia::date)
ON CONFLICT (nombre) DO UPDATE SET ultimo_dia = excluded.ultimo_dia;
