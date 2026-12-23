-- name: InsertarAuditoria :exec
-- Quién, cuándo, antes y después (H-CLI-02). La app solo inserta.
INSERT INTO auditoria_credito (id, tenant_id, cliente_id, actor, accion, antes, despues, trace_id)
VALUES (@id, @tenant_id, @cliente_id, @actor, @accion, @antes, @despues, @trace_id);
