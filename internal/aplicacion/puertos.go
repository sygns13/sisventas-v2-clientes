package aplicacion

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/peru"

	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
)

// Repositorio abre transacciones del tenant del contexto.
type Repositorio interface {
	// EnTx ejecuta fn en una transacción con RLS del tenant del contexto:
	// commit si devuelve nil, rollback si no.
	EnTx(ctx context.Context, fn func(tx Tx) error) error

	// Lo que sigue es global: no usa el tenant del contexto.

	// ContribuyenteEnCache consultado después de desde; nil si no hay.
	ContribuyenteEnCache(ctx context.Context, ruc string, desde time.Time) (*dominio.Contribuyente, error)
	GuardarContribuyente(ctx context.Context, x dominio.Contribuyente) error
	// PurgarCache borra lo consultado antes de antes.
	PurgarCache(ctx context.Context, antes time.Time) error
	// TenantsPorConsultar: con consultas pendientes hasta hasta, el más antiguo primero.
	TenantsPorConsultar(ctx context.Context, hasta time.Time) ([]uuid.UUID, error)
	// TenantsConCredito: con algún RUC con línea de crédito.
	TenantsConCredito(ctx context.Context) ([]uuid.UUID, error)
	// TareaHecha: la tarea diaria ya corrió el día de dia (o después).
	TareaHecha(ctx context.Context, nombre string, dia time.Time) (bool, error)
	MarcarTarea(ctx context.Context, nombre string, dia time.Time) error
}

// ConsultaContribuyente: puerto de la fuente de datos del RUC (P-CLI-01, R390).
// Nunca se llama dentro de una transacción.
type ConsultaContribuyente interface {
	// Configurada: false = sin proveedor; Consultar devuelve ErrSinProveedor.
	Configurada() bool
	// Consultar un RUC válido. Sus errores son los de abajo o el de ctx
	// cancelado, y nunca llevan el RUC (CLI-NF3).
	Consultar(ctx context.Context, ruc string) (dominio.Contribuyente, error)
}

// Errores de ConsultaContribuyente.
var (
	// ErrSinProveedor: no hay un adaptador configurado.
	ErrSinProveedor = errors.New("sin proveedor de consulta de RUC")
	// ErrNoFigura: el proveedor respondió que el RUC no existe.
	ErrNoFigura = errors.New("el RUC no figura en el padrón")
	// ErrProveedor: esta consulta falló (tiempo, red, 5xx, respuesta inválida).
	ErrProveedor = errors.New("la consulta de RUC falló")
	// ErrProveedorEnPausa: circuito abierto o límite de tasa. Las siguientes
	// también fallarían: hay que esperar.
	ErrProveedorEnPausa = errors.New("consulta de RUC en pausa")
)

// SinConsulta: adaptador "ninguno". La condición se registra a mano.
type SinConsulta struct{}

// Configurada es siempre false.
func (SinConsulta) Configurada() bool { return false }

// Consultar devuelve siempre ErrSinProveedor.
func (SinConsulta) Consultar(context.Context, string) (dominio.Contribuyente, error) {
	return dominio.Contribuyente{}, ErrSinProveedor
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
	// GuardarCliente guarda los datos, la condición (con su consulta
	// pendiente), el estado y la versión;
	// no el crédito.
	GuardarCliente(ctx context.Context, c dominio.Cliente, actor string) error
	// GuardarCredito guarda la línea, el bloqueo manual y la versión.
	GuardarCredito(ctx context.Context, c dominio.Cliente, actor string) error
	// GuardarCondicion guarda la condición SUNAT, su consulta pendiente y la
	// versión. No toca quién lo modificó: no lo pidió un usuario.
	GuardarCondicion(ctx context.Context, c dominio.Cliente) error
	// ConsultasPendientes hasta hasta, la más antigua primero.
	ConsultasPendientes(ctx context.Context, hasta time.Time, limite int) ([]ConsultaPendiente, error)
	// ProgramarConsultas deja pendientes los RUC con línea de crédito que no lo estén.
	ProgramarConsultas(ctx context.Context, en time.Time) (int, error)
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

// ConsultaPendiente de la condición SUNAT de un cliente.
type ConsultaPendiente struct {
	ClienteID uuid.UUID
	RUC       string
}

// Auditoria de un cambio de crédito (H-CLI-02) o de la condición manual (H-CLI-03).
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
