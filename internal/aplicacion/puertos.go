package aplicacion

import (
	"context"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/peru"

	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
)

// Repositorio abre transacciones del tenant del contexto.
type Repositorio interface {
	// EnTx ejecuta fn en una transacción con RLS del tenant del contexto:
	// commit si devuelve nil, rollback si no.
	EnTx(ctx context.Context, fn func(tx Tx) error) error
}

// Tx: lo que los casos de uso hacen dentro de una transacción.
type Tx interface {
	// TipoDocumento activo del catálogo 06; nil si no existe.
	TipoDocumento(ctx context.Context, codigo string) (*peru.Tipo, error)
	// ClienteParaActualizar bloquea la fila; dominio.ErrNoEncontrado si no
	// existe en el tenant.
	ClienteParaActualizar(ctx context.Context, id uuid.UUID) (dominio.Cliente, error)
	// ClientePorDocumento: activo o no; dominio.ErrNoEncontrado si no hay.
	ClientePorDocumento(ctx context.Context, d dominio.Documento) (dominio.Cliente, error)
	// InsertarCliente y GuardarCliente devuelven *dominio.ErrDocumentoDuplicado
	// (sin ClienteID) si el índice único rechaza una carrera (CLI-R1).
	InsertarCliente(ctx context.Context, c dominio.Cliente, actor string) error
	// GuardarCliente guarda los datos, la condición, el estado y la versión;
	// no el crédito.
	GuardarCliente(ctx context.Context, c dominio.Cliente, actor string) error
	// GuardarCredito guarda la línea, el bloqueo manual y la versión.
	GuardarCredito(ctx context.Context, c dominio.Cliente, actor string) error
	// GuardarSaldo guarda lo usado, su versión en Caja y la versión del
	// cliente. No toca quién lo modificó: no lo pidió un usuario.
	GuardarSaldo(ctx context.Context, c dominio.Cliente) error
	// Auditar agrega una fila a la auditoría de crédito (solo alta).
	Auditar(ctx context.Context, a Auditoria) error
	// InsertarClientesVarios devuelve false si el tenant ya lo tiene (CLI-R4).
	InsertarClientesVarios(ctx context.Context, c dominio.Cliente, actor string) (bool, error)
	// Publicar encola los eventos en el outbox, en orden (ADR-015).
	Publicar(ctx context.Context, evs ...Evento) error
}

// Auditoria de un cambio de crédito (H-CLI-02).
type Auditoria struct {
	Actor, Accion  string
	ClienteID      uuid.UUID
	Antes, Despues any
}

// Evento para el outbox: Data es el estado completo del agregado.
type Evento struct {
	Tipo     string
	Agregado uuid.UUID
	Version  int
	Data     any
}
