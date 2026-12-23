// Package permisos: permisos del servicio y su política rol → permisos
// (politica.yaml, embebida; ADR-019).
package permisos

import (
	"embed"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
)

// Permisos (05 requirements §5.1).
const (
	// Leer: clientes (GraphQL, T7).
	Leer = "clientes:leer"
	// Editar: registrar, modificar, activar, desactivar y consultar un RUC.
	Editar = "clientes:editar"
	// Credito: línea, bloqueo y condición SUNAT manual (P-CLI-03).
	Credito = "clientes:credito"

	// Solo cuentas de servicio, en el gRPC interno (T7).

	// LeerReplica: ObtenerClientes y ListarClientesTenant.
	LeerReplica = "clientes:replica-leer"
	// Snapshots: pedir ClientesSnapshot de tenants concretos.
	Snapshots = "clientes:snapshots"
	// SnapshotsTodos: además, pedirlo sin indicar tenants (= todos).
	SnapshotsTodos = "clientes:snapshots-todos"
)

//go:embed politica.yaml
var fsys embed.FS

// Politica carga la política embebida (pánico si el YAML es inválido: error
// de compilación del servicio, lo detecta la prueba).
func Politica() *auth.Politica { return auth.MustPolitica(fsys, "politica.yaml") }
