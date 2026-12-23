package nats

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/sygns13/sisventas-v2-libs-go/eventos"

	"github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/pg"
	"github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
)

const (
	// StreamCaja de JetStream (plataforma/nats/streams/CAJA.json).
	StreamCaja = "CAJA"
	// DurableCaja: consumidor (inbox y sv.dlq.<durable>).
	DurableCaja = "clientes-caja"
	// TipoSaldoClienteActualizado: saldo por cobrar de un cliente (10-caja design §4).
	TipoSaldoClienteActualizado = "pe.sisventas.caja.SaldoClienteActualizado.v1"
)

// SaldoClienteActualizado proyecta el crédito usado (H-CLI-02). Son errores
// permanentes (DLQ, sin reintentos; R384): un payload fuera de contrato, con
// saldo negativo incluido, y un cliente que no existe en el tenant.
func SaldoClienteActualizado(ctx context.Context, tx pgx.Tx, e eventos.Event) error {
	if e.Type != TipoSaldoClienteActualizado {
		return eventos.Permanente(fmt.Errorf("tipo inesperado %s", e.Type))
	}
	var d struct {
		ClienteID      uuid.UUID `json:"clienteId"`
		SaldoPorCobrar string    `json:"saldoPorCobrar"`
		Version        int64     `json:"version"`
	}
	if err := e.Decode(&d); err != nil {
		return eventos.Permanente(fmt.Errorf("data inválida: %w", err))
	}
	if d.ClienteID != e.Subject || d.Version != e.AggregateVersion {
		return eventos.Permanente(errors.New("clienteId o version no coinciden con el sobre"))
	}
	saldo, err := dominio.ParseDinero(d.SaldoPorCobrar)
	if err != nil {
		return eventos.Permanente(fmt.Errorf("saldoPorCobrar: %w", err))
	}
	err = aplicacion.ProyectarSaldo(ctx, pg.TxDe(tx, e.TenantID), aplicacion.Saldo{ClienteID: d.ClienteID, Importe: saldo, Version: d.Version})
	if errors.Is(err, dominio.ErrNoEncontrado) {
		return eventos.Permanente(fmt.Errorf("cliente %s: %w", d.ClienteID, err))
	}
	return err
}

// ConsumirCaja corre hasta que ctx termine, como ConsumirOrganizacion.
func ConsumirCaja(ctx context.Context, js jetstream.JetStream, pool *pgxpool.Pool) error {
	subject, err := eventos.SubjectNATS(TipoSaldoClienteActualizado)
	if err != nil {
		return err
	}
	return eventos.Consume(ctx, js, eventos.ConsumerSpec{
		Pool: pool, Stream: StreamCaja, Durable: DurableCaja, Subjects: []string{subject},
	}, SaldoClienteActualizado)
}
