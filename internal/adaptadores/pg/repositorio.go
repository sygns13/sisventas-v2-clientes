package pg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/trace"

	"github.com/sygns13/sisventas-v2-libs-go/datos"
	"github.com/sygns13/sisventas-v2-libs-go/eventos"
	"github.com/sygns13/sisventas-v2-libs-go/peru"
	"github.com/sygns13/sisventas-v2-libs-go/tenant"

	"github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/pg/sqlc"
	"github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
)

// Repositorio implementa aplicacion.Repositorio sobre el pool del rol
// clientes_app (RLS por tenant).
type Repositorio struct {
	pool *pgxpool.Pool
}

// NuevoRepositorio crea el repositorio.
func NuevoRepositorio(pool *pgxpool.Pool) *Repositorio { return &Repositorio{pool: pool} }

var _ aplicacion.Repositorio = (*Repositorio)(nil)

// EnTx abre una transacción del tenant del contexto (datos.InTenantTx).
func (r *Repositorio) EnTx(ctx context.Context, fn func(tx aplicacion.Tx) error) error {
	tid, ok := tenant.From(ctx)
	if !ok {
		return datos.ErrSinTenant
	}
	return datos.InTenantTx(ctx, r.pool, func(tx pgx.Tx) error { return fn(TxDe(tx, tid)) })
}

// TxDe adapta una transacción ya abierta con el tenant fijado: la de la inbox
// de un consumidor (eventos.Handler).
func TxDe(tx pgx.Tx, tid uuid.UUID) aplicacion.Tx {
	return &txPG{tx: tx, q: sqlc.New(tx), tenant: tid}
}

type txPG struct {
	tx     pgx.Tx
	q      *sqlc.Queries
	tenant uuid.UUID
}

func (t *txPG) TipoDocumento(ctx context.Context, codigo string) (*peru.Tipo, error) {
	f, err := t.q.ObtenerTipoDocumentoIdentidad(ctx, codigo)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &peru.Tipo{
		Codigo: f.Codigo, LongitudMin: deInt2(f.LongitudMin), LongitudMax: deInt2(f.LongitudMax), SoloDigitos: f.SoloDigitos,
	}, nil
}

func (t *txPG) ClienteParaActualizar(ctx context.Context, id uuid.UUID) (dominio.Cliente, error) {
	f, err := t.q.ClienteParaActualizar(ctx, id)
	if err != nil {
		return dominio.Cliente{}, noEncontrado(err)
	}
	return aCliente(f)
}

func (t *txPG) ClientePorDocumento(ctx context.Context, d dominio.Documento) (dominio.Cliente, error) {
	f, err := t.q.ClientePorDocumento(ctx, sqlc.ClientePorDocumentoParams{TipoDocumento: d.Tipo, NumeroDocumento: d.Numero})
	if err != nil {
		return dominio.Cliente{}, noEncontrado(err)
	}
	return aCliente(sqlc.ClienteParaActualizarRow(f))
}

func (t *txPG) InsertarCliente(ctx context.Context, c dominio.Cliente, actor string) error {
	return unicidad(t.q.InsertarCliente(ctx, sqlc.InsertarClienteParams{
		ID: c.ID, TenantID: t.tenant, TipoDocumento: c.Documento.Tipo, NumeroDocumento: c.Documento.Numero,
		Nombre: c.Nombre, NombreComercial: aTexto(c.NombreComercial), Direccion: aTexto(c.Direccion),
		Ubigeo: aTexto(c.Ubigeo), Correos: c.Correos, Telefono: aTexto(c.Telefono),
		CondicionSunat: string(c.Condicion.Condicion), EstadoContribuyente: aTexto(c.Condicion.Estado),
		CondicionConsultadaEn: aInstante(c.Condicion.ConsultadaEn), CondicionFuente: aTexto(c.Condicion.Fuente),
		CondicionConsultarEn: aInstante(c.Consulta.En), Actor: aTexto(&actor),
	}))
}

func (t *txPG) InsertarClientesVarios(ctx context.Context, c dominio.Cliente, actor string) (bool, error) {
	n, err := t.q.InsertarClientesVarios(ctx, sqlc.InsertarClientesVariosParams{
		ID: c.ID, TenantID: t.tenant, TipoDocumento: c.Documento.Tipo, NumeroDocumento: c.Documento.Numero,
		Nombre: c.Nombre, CondicionSunat: string(c.Condicion.Condicion), Actor: aTexto(&actor),
	})
	return n == 1, err
}

func (t *txPG) GuardarCliente(ctx context.Context, c dominio.Cliente, actor string) error {
	n, err := t.q.GuardarCliente(ctx, sqlc.GuardarClienteParams{
		TipoDocumento: c.Documento.Tipo, NumeroDocumento: c.Documento.Numero, Nombre: c.Nombre,
		NombreComercial: aTexto(c.NombreComercial), Direccion: aTexto(c.Direccion), Ubigeo: aTexto(c.Ubigeo),
		Correos: c.Correos, Telefono: aTexto(c.Telefono), CondicionSunat: string(c.Condicion.Condicion),
		EstadoContribuyente: aTexto(c.Condicion.Estado), CondicionConsultadaEn: aInstante(c.Condicion.ConsultadaEn),
		CondicionFuente: aTexto(c.Condicion.Fuente), CondicionConsultarEn: aInstante(c.Consulta.En),
		CondicionIntentos: aIntentos(c.Consulta.Intentos), Activo: c.Activo,
		Version: int32(c.Version), //nolint:gosec // G115: viene de una columna integer, más 1
		Actor:   aTexto(&actor), ID: c.ID,
	})
	return unaFila(n, unicidad(err))
}

func (t *txPG) GuardarCredito(ctx context.Context, c dominio.Cliente, actor string) error {
	return unaFila(t.q.GuardarCredito(ctx, sqlc.GuardarCreditoParams{
		LineaCredito: aNumeric(c.Credito.Linea), CreditoBloqueado: c.Credito.BloqueoManual,
		Version: int32(c.Version), //nolint:gosec // G115: viene de una columna integer, más 1
		Actor:   aTexto(&actor), ID: c.ID,
	}))
}

func (t *txPG) GuardarSaldo(ctx context.Context, c dominio.Cliente) error {
	return unaFila(t.q.GuardarSaldo(ctx, sqlc.GuardarSaldoParams{
		CreditoUsado: aNumeric(c.Credito.Usado), CreditoUsadoVersion: c.Credito.UsadoVersion,
		Version: int32(c.Version), //nolint:gosec // G115: viene de una columna integer, más 1
		ID:      c.ID,
	}))
}

// unaFila: el UPDATE por id tocó su fila.
func unaFila(n int64, err error) error {
	if err == nil && n != 1 {
		return dominio.ErrNoEncontrado
	}
	return err
}

func (t *txPG) Auditar(ctx context.Context, a aplicacion.Auditoria) error {
	id, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("pg: id de auditoría: %w", err)
	}
	antes, err := json.Marshal(a.Antes)
	if err != nil {
		return fmt.Errorf("pg: serializar auditoría: %w", err)
	}
	despues, err := json.Marshal(a.Despues)
	if err != nil {
		return fmt.Errorf("pg: serializar auditoría: %w", err)
	}
	var traza pgtype.Text
	if sc := trace.SpanContextFromContext(ctx); sc.HasTraceID() {
		traza = pgtype.Text{String: sc.TraceID().String(), Valid: true}
	}
	return t.q.InsertarAuditoria(ctx, sqlc.InsertarAuditoriaParams{
		ID: id, TenantID: t.tenant, ClienteID: a.ClienteID, Actor: a.Actor, Accion: a.Accion,
		Antes: antes, Despues: despues, TraceID: traza,
	})
}

func (t *txPG) Publicar(ctx context.Context, evs ...aplicacion.Evento) error {
	lote := make([]eventos.Event, 0, len(evs))
	for _, e := range evs {
		ev, err := eventos.Nuevo(e.Tipo, e.Agregado, int64(e.Version), e.Data)
		if err != nil {
			return err
		}
		lote = append(lote, ev)
	}
	return eventos.EnqueueLote(ctx, t.tx, lote)
}

func noEncontrado(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return dominio.ErrNoEncontrado
	}
	return err
}

// restriccionDocumento: UNIQUE de 00001_clientes.sql, segunda barrera de CLI-R1.
const restriccionDocumento = "clientes_documento"

func unicidad(err error) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == datos.CodigoUnico && pe.ConstraintName == restriccionDocumento {
		return &dominio.ErrDocumentoDuplicado{}
	}
	return err
}
