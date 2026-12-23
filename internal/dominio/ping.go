// Package dominio tiene las entidades y reglas puras del servicio (sin E/S).
//
// Ping es el agregado del walking skeleton (01-plataforma T7): recorre HTTP →
// outbox → NATS → consumidor. En un servicio nuevo sirve de ejemplo y de
// prueba de humo; se reemplaza o se borra al agregar el dominio real.
package dominio

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// MaxMensaje: largo máximo del mensaje, en caracteres (contratos: maxLength 200).
const MaxMensaje = 200

// TipoPingRegistrado del evento (contratos/eventos/clientes/PingRegistrado.v1).
const TipoPingRegistrado = "pe.sisventas.clientes.PingRegistrado.v1"

// ErrMensajeInvalido: mensaje vacío o de más de MaxMensaje caracteres.
var ErrMensajeInvalido = errors.New("dominio: mensaje inválido")

// Ping registrado por un cliente.
type Ping struct {
	ID           uuid.UUID // UUIDv7 (ADR-012)
	Mensaje      string
	RegistradoEn time.Time // UTC
}

// NuevoPing valida el mensaje y crea el ping con un id UUIDv7.
func NuevoPing(mensaje string, ahora time.Time) (Ping, error) {
	if strings.TrimSpace(mensaje) == "" || !utf8.ValidString(mensaje) ||
		utf8.RuneCountInString(mensaje) > MaxMensaje {
		return Ping{}, ErrMensajeInvalido
	}
	id, err := uuid.NewV7()
	if err != nil {
		return Ping{}, fmt.Errorf("dominio: generar id: %w", err)
	}
	return Ping{ID: id, Mensaje: mensaje, RegistradoEn: ahora.UTC()}, nil
}

// PingRegistrado es el data del evento TipoPingRegistrado.
type PingRegistrado struct {
	PingID       uuid.UUID `json:"pingId"`
	Mensaje      string    `json:"mensaje"`
	RegistradoEn time.Time `json:"registradoEn"`
}

// Registrado devuelve el evento del ping.
func (p Ping) Registrado() PingRegistrado {
	return PingRegistrado{PingID: p.ID, Mensaje: p.Mensaje, RegistradoEn: p.RegistradoEn}
}
