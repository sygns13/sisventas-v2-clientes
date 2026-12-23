// Package aplicacion tiene los casos de uso y los puertos que implementan los
// adaptadores (hexagonal, 01-plataforma design §6).
package aplicacion

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
)

// ErrNoEncontrado: el recurso no existe para el tenant del contexto.
var ErrNoEncontrado = errors.New("aplicacion: no encontrado")

// Pings es el puerto de persistencia de pings. El tenant sale del contexto
// (tenant.From) y la BD lo aplica con RLS (ADR-005).
type Pings interface {
	// Registrar guarda el ping y encola PingRegistrado en la misma transacción.
	Registrar(ctx context.Context, p dominio.Ping) error
	// Obtener devuelve ErrNoEncontrado si no existe para el tenant.
	Obtener(ctx context.Context, id uuid.UUID) (dominio.Ping, error)
}

// Servicio de pings.
type Servicio struct {
	pings Pings
	ahora func() time.Time
}

// NuevoServicio crea el servicio sobre el puerto pings.
func NuevoServicio(pings Pings) *Servicio {
	return &Servicio{pings: pings, ahora: time.Now}
}

// Registrar valida y registra un ping.
func (s *Servicio) Registrar(ctx context.Context, mensaje string) (dominio.Ping, error) {
	p, err := dominio.NuevoPing(mensaje, s.ahora())
	if err != nil {
		return dominio.Ping{}, err
	}
	if err := s.pings.Registrar(ctx, p); err != nil {
		return dominio.Ping{}, err
	}
	return p, nil
}

// Obtener un ping del tenant del contexto.
func (s *Servicio) Obtener(ctx context.Context, id uuid.UUID) (dominio.Ping, error) {
	return s.pings.Obtener(ctx, id)
}
