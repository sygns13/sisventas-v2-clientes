-- name: InsertarPing :exec
INSERT INTO pings (tenant_id, id, mensaje, registrado_en)
VALUES (@tenant_id, @id, @mensaje, @registrado_en);

-- name: ObtenerPing :one
SELECT id, mensaje, registrado_en FROM pings WHERE id = @id;

-- name: IncrementarContador :exec
INSERT INTO contadores (tenant_id, total) VALUES (@tenant_id, 1)
ON CONFLICT (tenant_id) DO UPDATE SET total = contadores.total + 1;

-- name: ObtenerContador :one
SELECT total FROM contadores WHERE tenant_id = @tenant_id;
