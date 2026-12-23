// Package pg implementa los puertos de persistencia con PostgreSQL: pool del
// rol clientes_app, transacciones por tenant (RLS) y SQL tipado con sqlc.
package pg

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sygns13/sisventas-v2-libs-go/datos"
	"github.com/sygns13/sisventas-v2-libs-go/eventos"
	"github.com/sygns13/sisventas-v2-libs-go/tenant"

	"github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/pg/sqlc"
	"github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
)

// Pings implementa aplicacion.Pings.
type Pings struct{ pool *pgxpool.Pool }

var _ aplicacion.Pings = (*Pings)(nil)

// NuevoPings sobre el pool del rol clientes_app.
func NuevoPings(pool *pgxpool.Pool) *Pings { return &Pings{pool: pool} }

// Registrar inserta el ping y encola PingRegistrado (outbox) en la misma
// transacción del tenant del contexto.
func (a *Pings) Registrar(ctx context.Context, p dominio.Ping) error {
	return datos.InTenantTx(ctx, a.pool, func(tx pgx.Tx) error {
		tid, _ := tenant.From(ctx) // InTenantTx ya verificó que existe
		err := sqlc.New(tx).InsertarPing(ctx, sqlc.InsertarPingParams{
			TenantID: tid, ID: p.ID, Mensaje: p.Mensaje, RegistradoEn: p.RegistradoEn,
		})
		if err != nil {
			return err
		}
		e, err := eventos.Nuevo(dominio.TipoPingRegistrado, p.ID, 1, p.Registrado())
		if err != nil {
			return err
		}
		return eventos.Enqueue(ctx, tx, e)
	})
}

// Obtener lee el ping bajo RLS: de otro tenant da ErrNoEncontrado.
func (a *Pings) Obtener(ctx context.Context, id uuid.UUID) (dominio.Ping, error) {
	var p dominio.Ping
	err := datos.InTenantTx(ctx, a.pool, func(tx pgx.Tx) error {
		f, err := sqlc.New(tx).ObtenerPing(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return aplicacion.ErrNoEncontrado
		}
		p = dominio.Ping{ID: f.ID, Mensaje: f.Mensaje, RegistradoEn: f.RegistradoEn.UTC()}
		return err
	})
	return p, err
}
