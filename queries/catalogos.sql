-- Catálogo SUNAT 06 (global, sin RLS, solo lectura para _app).

-- name: ListarTiposDocumentoIdentidad :many
SELECT codigo, abreviatura, descripcion, longitud_min, longitud_max, solo_digitos
  FROM tipos_documento_identidad
 WHERE activo
 ORDER BY codigo;

-- name: ObtenerTipoDocumentoIdentidad :one
-- Datos que recibe peru.ValidarDocumento (CLI-R2); sin fila = tipo desconocido o inactivo.
SELECT codigo, abreviatura, descripcion, longitud_min, longitud_max, solo_digitos
  FROM tipos_documento_identidad
 WHERE codigo = $1 AND activo;
