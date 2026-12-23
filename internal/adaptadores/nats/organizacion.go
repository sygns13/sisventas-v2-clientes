package nats

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/sygns13/sisventas-v2-libs-go/eventos"

	"github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/pg"
	"github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"
)

const (
	// StreamOrganizacion de JetStream (plataforma/nats/streams/ORGANIZACION.json).
	StreamOrganizacion = "ORGANIZACION"
	// DurableOrganizacion: consumidor (inbox y sv.dlq.<durable>).
	DurableOrganizacion = "clientes-organizacion"
	// TipoEmpresaRegistrada: alta de una empresa (03-organizacion design §5).
	TipoEmpresaRegistrada = "pe.sisventas.organizacion.EmpresaRegistrada.v1"
)

// EmpresaRegistrada crea "Clientes varios" en la empresa nueva (H-CLI-04).
// Solo usa el tenant del sobre. OrganizacionSnapshot no se consume: una
// instantánea no dispara efectos de negocio (ADR-015 §7) y las empresas
// migradas lo reciben de migracion-datos (T8).
func EmpresaRegistrada(ctx context.Context, tx pgx.Tx, e eventos.Event) error {
	if e.Type != TipoEmpresaRegistrada {
		return eventos.Permanente(fmt.Errorf("tipo inesperado %s", e.Type))
	}
	return aplicacion.CrearClientesVarios(ctx, pg.TxDe(tx, e.TenantID))
}

// ConsumirOrganizacion corre hasta que ctx termine. pool es el del rol
// clientes_app; js, el de la conexión NATS de consumidores (R86).
func ConsumirOrganizacion(ctx context.Context, js jetstream.JetStream, pool *pgxpool.Pool) error {
	subject, err := eventos.SubjectNATS(TipoEmpresaRegistrada)
	if err != nil {
		return err
	}
	return eventos.Consume(ctx, js, eventos.ConsumerSpec{
		Pool: pool, Stream: StreamOrganizacion, Durable: DurableOrganizacion, Subjects: []string{subject},
	}, EmpresaRegistrada)
}
