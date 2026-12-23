// Package nats tiene los consumidores de eventos del servicio (ADR-015): cada
// uno es un eventos.Handler que corre en la transacción de la inbox, con el
// tenant del evento fijado (RLS).
package nats

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/sygns13/sisventas-v2-libs-go/eventos"

	"github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/pg/sqlc"
	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
)

const (
	// Stream de JetStream del contexto (plataforma/nats/streams/CLIENTES.json).
	Stream = "CLIENTES"
	// DurableContador: consumidor de PingRegistrado (inbox y sv.dlq.<durable>).
	DurableContador = "clientes-contador"
)

// Contador incrementa el contador del tenant por cada PingRegistrado. La
// inbox garantiza que un duplicado no suma dos veces.
func Contador(ctx context.Context, tx pgx.Tx, e eventos.Event) error {
	var d dominio.PingRegistrado
	if err := e.Decode(&d); err != nil {
		return eventos.Permanente(fmt.Errorf("data de %s: %w", e.Type, err))
	}
	return sqlc.New(tx).IncrementarContador(ctx, e.TenantID)
}

// ConsumirContador procesa PingRegistrado hasta que ctx termine. pool es el
// del rol clientes_app; js, el de la conexión NATS de consumidores.
func ConsumirContador(ctx context.Context, js jetstream.JetStream, pool *pgxpool.Pool) error {
	subj, err := eventos.SubjectNATS(dominio.TipoPingRegistrado)
	if err != nil {
		return err
	}
	return eventos.Consume(ctx, js, eventos.ConsumerSpec{
		Pool:     pool,
		Stream:   Stream,
		Durable:  DurableContador,
		Subjects: []string{subj},
	}, Contador)
}
