package aplicacion

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/tenant"

	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
)

// TipoClientesSnapshot: página de la instantánea del tenant (design §4; ADR-015 §7).
const TipoClientesSnapshot = "pe.sisventas.clientes.ClientesSnapshot.v1"

const (
	// MaxClientesLote: clientes por lote del gRPC y por lectura (contrato).
	MaxClientesLote = 500
	// maxClientesPagina: clientes por página del snapshot (contrato).
	maxClientesPagina = 1000
	// maxBytesPagina: tamaño de los elementos de una página, en JSON compacto.
	// NATS acepta mensajes de 1 MB con cabeceras; el sobre y los espacios que
	// jsonb agrega al payload del outbox suman cerca de un 10 %.
	maxBytesPagina = 800 << 10
)

// Instantaneas: lecturas para reconstruir réplicas (H-CLI-06).
type Instantaneas interface {
	// Tenants con algún cliente, de todas las empresas.
	Tenants(ctx context.Context) ([]uuid.UUID, error)
	// EnInstantanea ejecuta fn en una transacción del tenant del contexto en
	// la que todas las lecturas ven el mismo estado (REPEATABLE READ): commit
	// si devuelve nil, rollback si no.
	EnInstantanea(ctx context.Context, fn func(tx TxInstantanea) error) error
}

// TxInstantanea: lo que se lee, y se publica, dentro de EnInstantanea.
type TxInstantanea interface {
	// Clientes por id; los que no existen se omiten.
	Clientes(ctx context.Context, ids []uuid.UUID) ([]dominio.Cliente, error)
	// ClientesDesde: los limite siguientes a desde en orden de id (uuid.Nil
	// = desde el principio), activos o no.
	ClientesDesde(ctx context.Context, desde uuid.UUID, limite int) ([]dominio.Cliente, error)
	Publicar(ctx context.Context, evs ...Evento) error
}

// Replicas: casos de uso del gRPC interno (design §3.2).
type Replicas struct {
	repo    Instantaneas
	nuevoID func() (uuid.UUID, error)
}

// NuevasReplicas crea los casos de uso.
func NuevasReplicas(repo Instantaneas) *Replicas { return &Replicas{repo: repo, nuevoID: uuid.NewV7} }

// ObtenerClientes del tenant del contexto, activos o no. Los que no existen
// se omiten. El llamador acota ids a MaxClientesLote.
func (r *Replicas) ObtenerClientes(ctx context.Context, ids []uuid.UUID) (out []ClienteVista, err error) {
	err = r.repo.EnInstantanea(ctx, func(tx TxInstantanea) error {
		cs, err := tx.Clientes(ctx, ids)
		out = vistas(cs)
		return err
	})
	return out, err
}

// ListarClientes entrega todos los clientes del tenant del contexto, en orden
// de id. Cada lote se lee en su propia transacción y enviar corre sin ninguna
// abierta: un cliente lento no retiene conexiones.
func (r *Replicas) ListarClientes(ctx context.Context, enviar func(ClienteVista) error) error {
	desde := uuid.Nil
	for {
		var cs []dominio.Cliente
		if err := r.repo.EnInstantanea(ctx, func(tx TxInstantanea) (err error) {
			cs, err = tx.ClientesDesde(ctx, desde, MaxClientesLote)
			return err
		}); err != nil {
			return err
		}
		for _, v := range vistas(cs) {
			if err := enviar(v); err != nil {
				return err
			}
		}
		if len(cs) < MaxClientesLote {
			return nil
		}
		desde = cs[len(cs)-1].ID
	}
}

// paginaSnapshot: data de ClientesSnapshot (PaginaSnapshot de _tipos/clientes).
type paginaSnapshot struct {
	SnapshotID   uuid.UUID         `json:"snapshotId"`
	Pagina       int               `json:"pagina"`
	TotalPaginas int               `json:"totalPaginas"`
	Clientes     []json.RawMessage `json:"clientes"`
}

// SolicitarSnapshots encola las páginas de ClientesSnapshot de cada tenant:
// los de tenants o, vacío, todos. Un tenant desconocido →
// dominio.ErrNoEncontrado sin encolar nada. Cada tenant va en su propia
// transacción (todas sus páginas o ninguna). Devuelve los eventos encolados.
func (r *Replicas) SolicitarSnapshots(ctx context.Context, tenants []uuid.UUID) (int, error) {
	todos, err := r.repo.Tenants(ctx)
	if err != nil {
		return 0, err
	}
	if len(tenants) == 0 {
		tenants = todos
	}
	pedidos := make([]uuid.UUID, 0, len(tenants))
	for _, t := range tenants {
		if !slices.Contains(todos, t) {
			return 0, fmt.Errorf("tenant %s: %w", t, dominio.ErrNoEncontrado)
		}
		if !slices.Contains(pedidos, t) {
			pedidos = append(pedidos, t)
		}
	}
	total := 0
	for _, t := range pedidos {
		n, err := r.snapshot(tenant.With(ctx, t))
		if err != nil {
			return total, fmt.Errorf("snapshot del tenant %s: %w", t, err)
		}
		total += n
	}
	return total, nil
}

// snapshot recorre los clientes dos veces en la misma instantánea: la primera
// cuenta las páginas (totalPaginas va en todas) y la segunda las publica. Así
// nunca hay más de una página en memoria.
func (r *Replicas) snapshot(ctx context.Context) (int, error) {
	id, err := r.nuevoID()
	if err != nil {
		return 0, fmt.Errorf("aplicacion: generar id: %w", err)
	}
	total := 0
	err = r.repo.EnInstantanea(ctx, func(tx TxInstantanea) error {
		if err := paginar(ctx, tx, func([]json.RawMessage) error { total++; return nil }); err != nil {
			return err
		}
		n := 0
		return paginar(ctx, tx, func(cs []json.RawMessage) error {
			n++
			return tx.Publicar(ctx, Evento{Tipo: TipoClientesSnapshot, Agregado: id, Version: n,
				Data: paginaSnapshot{SnapshotID: id, Pagina: n, TotalPaginas: total, Clientes: cs}})
		})
	})
	if err != nil {
		return 0, err
	}
	return total, nil
}

// paginar arma las páginas y las pasa a emitir. Siempre hay al menos una,
// aunque esté vacía.
func paginar(ctx context.Context, tx TxInstantanea, emitir func([]json.RawMessage) error) error {
	pag, bytes := []json.RawMessage{}, 0
	for desde := uuid.Nil; ; {
		cs, err := tx.ClientesDesde(ctx, desde, MaxClientesLote)
		if err != nil {
			return err
		}
		for _, v := range vistas(cs) {
			b, err := json.Marshal(v)
			if err != nil {
				return fmt.Errorf("aplicacion: serializar snapshot: %w", err)
			}
			if len(pag) == maxClientesPagina || len(pag) > 0 && bytes+len(b) > maxBytesPagina {
				if err := emitir(pag); err != nil {
					return err
				}
				pag, bytes = []json.RawMessage{}, 0
			}
			pag = append(pag, b)
			bytes += len(b) + 1 // la coma
		}
		if len(cs) < MaxClientesLote {
			return emitir(pag)
		}
		desde = cs[len(cs)-1].ID
	}
}
