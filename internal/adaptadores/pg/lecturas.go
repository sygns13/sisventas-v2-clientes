package pg

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sygns13/sisventas-v2-libs-go/datos"

	"github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/pg/sqlc"
	"github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
)

// Lector implementa aplicacion.Lecturas (subgrafo GraphQL, T7) sobre el pool
// de clientes_app: los clientes en datos.InTenantTx (RLS), el catálogo SUNAT
// directo sobre el pool.
type Lector struct {
	pool *pgxpool.Pool
}

// NuevoLector crea el lector.
func NuevoLector(pool *pgxpool.Pool) *Lector { return &Lector{pool: pool} }

var _ aplicacion.Lecturas = (*Lector)(nil)

func (l *Lector) enTenant(ctx context.Context, fn func(q *sqlc.Queries) error) error {
	return datos.InTenantTx(ctx, l.pool, func(tx pgx.Tx) error { return fn(sqlc.New(tx)) })
}

// BuscarClientes busca los ids de la página y luego lee esos clientes, en la
// misma transacción.
func (l *Lector) BuscarClientes(ctx context.Context, f aplicacion.Filtro) (out []dominio.Cliente, total int, err error) {
	err = l.enTenant(ctx, func(q *sqlc.Queries) error {
		p := sqlc.BuscarClientesParams{
			Texto: f.Texto, Palabras: f.Palabras, Desde: int64(f.Desde),
			Limite: int32(f.Limite), //nolint:gosec // G115: validado (≤ TamanoMaximo)
		}
		if f.Activo != nil {
			p.Activo = pgtype.Bool{Bool: *f.Activo, Valid: true}
		}
		r, err := q.BuscarClientes(ctx, p)
		if err != nil {
			return err
		}
		total = int(r.Total)
		if len(r.Ids) == 0 {
			return nil
		}
		cs, err := clientesPorIDs(ctx, q, r.Ids)
		if err != nil {
			return err
		}
		porID := make(map[uuid.UUID]dominio.Cliente, len(cs))
		for _, c := range cs {
			porID[c.ID] = c
		}
		out = make([]dominio.Cliente, 0, len(cs))
		for _, id := range r.Ids {
			if c, ok := porID[id]; ok {
				out = append(out, c)
			}
		}
		return nil
	})
	return out, total, err
}

// ClientesPorID implementa aplicacion.Lecturas.
func (l *Lector) ClientesPorID(ctx context.Context, ids []uuid.UUID) (out []dominio.Cliente, err error) {
	err = l.enTenant(ctx, func(q *sqlc.Queries) (err error) {
		out, err = clientesPorIDs(ctx, q, ids)
		return err
	})
	return out, err
}

// ClientePorDocumento usa el índice único (tenant, tipo, número): la igualdad
// de text sí es leakproof.
func (l *Lector) ClientePorDocumento(ctx context.Context, d dominio.Documento) (out dominio.Cliente, err error) {
	err = l.enTenant(ctx, func(q *sqlc.Queries) error {
		f, err := q.ClientePorDocumento(ctx, sqlc.ClientePorDocumentoParams{TipoDocumento: d.Tipo, NumeroDocumento: d.Numero})
		if err != nil {
			return noEncontrado(err)
		}
		out, err = aCliente(sqlc.ClienteParaActualizarRow(f))
		return err
	})
	return out, err
}

// ClientesVarios implementa aplicacion.Lecturas.
func (l *Lector) ClientesVarios(ctx context.Context) (out dominio.Cliente, err error) {
	err = l.enTenant(ctx, func(q *sqlc.Queries) error {
		f, err := q.ClientesVarios(ctx)
		if err != nil {
			return noEncontrado(err)
		}
		out, err = aCliente(sqlc.ClienteParaActualizarRow(f))
		return err
	})
	return out, err
}

// TiposDocumento: catálogo 06.
func (l *Lector) TiposDocumento(ctx context.Context) ([]aplicacion.TipoDocumento, error) {
	filas, err := sqlc.New(l.pool).TodosLosTiposDocumento(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]aplicacion.TipoDocumento, 0, len(filas))
	for _, f := range filas {
		out = append(out, aplicacion.TipoDocumento{
			Codigo: f.Codigo, Abreviatura: f.Abreviatura, Descripcion: f.Descripcion,
			LongitudMin: deInt2(f.LongitudMin), LongitudMax: deInt2(f.LongitudMax), SoloDigitos: f.SoloDigitos,
		})
	}
	return out, nil
}

func clientesPorIDs(ctx context.Context, q *sqlc.Queries, ids []uuid.UUID) ([]dominio.Cliente, error) {
	filas, err := q.ClientesPorIds(ctx, ids)
	if err != nil {
		return nil, err
	}
	return aClientes(filas)
}

// aClientes convierte las filas de cualquier consulta con esas columnas.
func aClientes[F sqlc.ClientesPorIdsRow | sqlc.ClientesDesdeRow](filas []F) ([]dominio.Cliente, error) {
	out := make([]dominio.Cliente, 0, len(filas))
	for _, f := range filas {
		c, err := aCliente(sqlc.ClienteParaActualizarRow(f))
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}
