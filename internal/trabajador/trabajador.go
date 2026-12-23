// Package trabajador consulta en segundo plano la condición SUNAT
// (H-CLI-03, design §5): cada SV_CONDICION_CADA programa el ciclo diario si ya
// toca y atiende las consultas pendientes (alta, "actualizar", ciclo diario y
// reintentos). Una sola réplica a la vez.
package trabajador

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"

	"github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"
)

const instrumentacion = "github.com/sygns13/sisventas-v2-clientes/internal/trabajador"

// Casos de uso (*aplicacion.Servicio).
type Casos interface {
	ProgramarCicloDiario(ctx context.Context, hora time.Duration) (int, error)
	ProcesarConsultas(ctx context.Context) (aplicacion.ReporteConsultas, error)
}

// Bloqueo ejecuta fn solo si ninguna otra réplica está en un ciclo
// (pg.Repositorio.ConBloqueo).
type Bloqueo func(ctx context.Context, fn func(ctx context.Context) error) (ok bool, err error)

// Config (prefijo SV).
type Config struct {
	// Cada cuánto se miran las consultas pendientes.
	Cada time.Duration `env:"CONDICION_CADA" default:"5s"`
	// Hora de Lima del ciclo diario, HH:MM.
	Hora string `env:"JOB_CONDICION_HORA" default:"03:00"`
}

// Trabajador de la condición SUNAT.
type Trabajador struct {
	casos   Casos
	bloqueo Bloqueo
	cada    time.Duration
	hora    time.Duration
}

// Nuevo valida la configuración.
func Nuevo(casos Casos, bloqueo Bloqueo, cfg Config) (*Trabajador, error) {
	h, err := time.Parse("15:04", cfg.Hora)
	if err != nil {
		return nil, fmt.Errorf("trabajador: SV_JOB_CONDICION_HORA %q: se espera HH:MM", cfg.Hora)
	}
	if cfg.Cada <= 0 {
		return nil, fmt.Errorf("trabajador: SV_CONDICION_CADA %s: debe ser positivo", cfg.Cada)
	}
	hora := time.Duration(h.Hour())*time.Hour + time.Duration(h.Minute())*time.Minute
	return &Trabajador{casos: casos, bloqueo: bloqueo, cada: cfg.Cada, hora: hora}, nil
}

// Ejecutar corre ciclos hasta que ctx termina. Un ciclo fallido solo se
// registra: el siguiente lo reintenta.
func (t *Trabajador) Ejecutar(ctx context.Context) error {
	tic := time.NewTicker(t.cada)
	defer tic.Stop()
	for {
		if err := t.Ciclo(ctx); err != nil && ctx.Err() == nil {
			slog.ErrorContext(ctx, "ciclo de la condición SUNAT", slog.Any("error", err))
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tic.C:
		}
	}
}

// Ciclo hace una pasada, si obtiene el bloqueo.
func (t *Trabajador) Ciclo(ctx context.Context) error {
	_, err := t.bloqueo(ctx, func(ctx context.Context) error {
		n, err := t.casos.ProgramarCicloDiario(ctx, t.hora)
		if err != nil {
			// Las pendientes se atienden igual.
			slog.ErrorContext(ctx, "programar el ciclo diario de la condición SUNAT", slog.Any("error", err))
		} else if n > 0 {
			slog.InfoContext(ctx, "ciclo diario de la condición SUNAT programado", slog.Int("clientes", n))
		}
		rep, err := t.casos.ProcesarConsultas(ctx)
		if rep.Consultadas+rep.Fallidas > 0 {
			slog.InfoContext(ctx, "condición SUNAT consultada", slog.Int("consultadas", rep.Consultadas), slog.Int("cambiadas", rep.Cambiadas),
				slog.Int("no_figuran", rep.NoFiguran), slog.Int("fallidas", rep.Fallidas), slog.Bool("en_pausa", rep.EnPausa))
		}
		return err
	})
	return err
}

// MedirDesconocida registra el gauge clientes_condicion_desconocida (design
// §6), que se calcula al exportar las métricas.
func MedirDesconocida(total func(ctx context.Context) (int64, error)) error {
	_, err := otel.Meter(instrumentacion).Int64ObservableGauge("clientes_condicion_desconocida",
		metric.WithDescription("Clientes con condición SUNAT DESCONOCIDO, de todas las empresas"),
		metric.WithInt64Callback(func(ctx context.Context, o metric.Int64Observer) error {
			n, err := total(ctx)
			if err == nil {
				o.Observe(n)
			}
			return err
		}))
	return err
}
