package graphqlapi

import (
	"context"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Valores de la etiqueta "tipo" de la métrica.
const (
	busquedaTexto     = "texto"
	busquedaDocumento = "documento"
)

// mBusqueda: clientes_busqueda_duracion_seconds en Prometheus (design §6).
// Los cortes incluyen los umbrales de CLI-NF1 (30 y 100 ms).
var mBusqueda, _ = otel.Meter("github.com/sygns13/sisventas-v2-clientes/graphql").Float64Histogram(
	"clientes.busqueda.duracion", metric.WithUnit("s"),
	metric.WithDescription("Duración de la búsqueda de clientes por texto o por documento (CLI-NF1)"),
	metric.WithExplicitBucketBoundaries(0.005, 0.01, 0.02, 0.03, 0.05, 0.1, 0.15, 0.25, 0.5, 1, 2.5))

func medirBusqueda(ctx context.Context, tipo string, inicio time.Time) {
	mBusqueda.Record(ctx, time.Since(inicio).Seconds(), metric.WithAttributes(attribute.String("tipo", tipo)))
}
