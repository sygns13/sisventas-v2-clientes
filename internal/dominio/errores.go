package dominio

import (
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"
)

// Errores de dominio; los adaptadores los traducen (HTTP: 404, 412, 403, 422).
var (
	// ErrNoEncontrado: el recurso no existe en el tenant (de otro tenant
	// también: RLS no lo ve).
	ErrNoEncontrado = errors.New("no encontrado")
	// ErrVersion: la versión de If-Match no es la actual (concurrencia optimista).
	ErrVersion = errors.New("la versión cambió")
	// ErrInmutable: "Clientes varios" no se edita ni se desactiva (CLI-R4).
	ErrInmutable = errors.New("clientes varios es inmutable")
	// ErrRequiereCredito: cambiar el documento de un cliente con línea de
	// crédito reinicia su condición SUNAT, y con ella el bloqueo por
	// NO_HABIDO: exige clientes:credito (R380).
	ErrRequiereCredito = errors.New("cambiar el documento de un cliente con línea de crédito exige permiso de crédito")
	// ErrNoEsRUC: solo un RUC tiene condición SUNAT (H-CLI-03).
	ErrNoEsRUC = errors.New("el documento no es un RUC")
)

// Errores acumula mensajes por campo (nombres del contrato REST, camelCase).
type Errores map[string][]string

// Agregar suma un mensaje al campo.
func (e Errores) Agregar(campo, msg string) { e[campo] = append(e[campo], msg) }

// Err devuelve *ErrValidacion si hay errores, nil si no.
func (e Errores) Err() error {
	if len(e) == 0 {
		return nil
	}
	return &ErrValidacion{Campos: maps.Clone(e)}
}

// ErrValidacion: datos inválidos (422 con errors[campo]). Error() solo nombra
// los campos: nunca sus valores (CLI-NF3).
type ErrValidacion struct {
	Campos map[string][]string
}

func (e *ErrValidacion) Error() string {
	return "datos inválidos: " + strings.Join(slices.Sorted(maps.Keys(e.Campos)), ", ")
}

// Validacion arma un *ErrValidacion de un solo campo.
func Validacion(campo, msg string) error {
	return &ErrValidacion{Campos: map[string][]string{campo: {msg}}}
}

// ErrDocumentoDuplicado: otro cliente del tenant, activo o no, ya tiene ese
// tipo y número (CLI-R1; 422 con clienteId, R372).
type ErrDocumentoDuplicado struct {
	ClienteID uuid.UUID // uuid.Nil: lo rechazó el índice único y aún no se sabe cuál es
}

func (e *ErrDocumentoDuplicado) Error() string { return "documento repetido" }
