package pg

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sygns13/sisventas-v2-libs-go/datos"
	"github.com/sygns13/sisventas-v2-libs-go/tenant"

	"github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/pg/sqlc"
	"github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
)

var _ aplicacion.Instantaneas = (*Repositorio)(nil)

// Tenants implementa aplicacion.Instantaneas (clientes_tenants(), SECURITY
// DEFINER: clientes_app no ve otros tenants). Sin tenant en el contexto.
func (r *Repositorio) Tenants(ctx context.Context) ([]uuid.UUID, error) {
	return sqlc.New(r.pool).Tenants(ctx)
}

// EnInstantanea es EnTx en REPEATABLE READ. datos.InTenantTx no permite
// elegir el aislamiento (y ya no se puede cambiar tras su primera sentencia):
// aquí se abre la transacción y se fija el tenant igual que allí.
func (r *Repositorio) EnInstantanea(ctx context.Context, fn func(tx aplicacion.TxInstantanea) error) error {
	tid, ok := tenant.From(ctx)
	if !ok {
		return datos.ErrSinTenant
	}
	return pgx.BeginTxFunc(ctx, r.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", tid.String()); err != nil {
			return fmt.Errorf("pg: fijar tenant: %w", err)
		}
		return fn(&txPG{tx: tx, q: sqlc.New(tx), tenant: tid})
	})
}

func (t *txPG) Clientes(ctx context.Context, ids []uuid.UUID) ([]dominio.Cliente, error) {
	return clientesPorIDs(ctx, t.q, ids)
}

func (t *txPG) ClientesDesde(ctx context.Context, desde uuid.UUID, limite int) ([]dominio.Cliente, error) {
	filas, err := t.q.ClientesDesde(ctx, sqlc.ClientesDesdeParams{
		Desde:  desde,
		Limite: int32(limite), //nolint:gosec // G115: MaxClientesLote
	})
	if err != nil {
		return nil, err
	}
	return aClientes(filas)
}
