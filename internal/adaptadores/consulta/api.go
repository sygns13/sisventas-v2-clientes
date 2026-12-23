// Package consulta implementa el puerto aplicacion.ConsultaContribuyente con
// una API HTTP de terceros en el formato de Decolecta (P-CLI-01, R390;
// https://decolecta.gitbook.io/docs/servicios/integrations, leído el
// 2026-12-23):
//
//	GET {URL}/v1/sunat/ruc?numero={ruc}   Authorization: Bearer {token}
//	200 {"razon_social", "numero_documento", "estado", "condicion", "direccion", "ubigeo", …}
//	422 {"message": "ruc no valido"}
//
// Deadline, circuit breaker, límite de tasa y pausa por 429 (CLI-NF2). La
// caché es del caso de uso. En local lo atiende cmd/simulador-ruc. Ni errores
// ni trazas ni métricas llevan el RUC (CLI-NF3).
package consulta

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/time/rate"

	"github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
)

const instrumentacion = "github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/consulta"

// Proveedores de SV_CONSULTA_PROVEEDOR.
const (
	ProveedorNinguno = "ninguno" // solo registro manual
	ProveedorAPI     = "api"
)

// Pausa tras un 429: la de Retry-After, dentro de estos límites.
const (
	pausaPorDefecto = time.Minute
	pausaMaxima     = time.Hour
	maxRespuesta    = 256 << 10
)

// Config del adaptador (prefijo SV_CONSULTA).
type Config struct {
	Proveedor string        `env:"PROVEEDOR" default:"ninguno"`
	URL       string        `env:"URL"`                  // base, p. ej. https://api.decolecta.com
	Token     string        `env:"TOKEN"`                // secreto: solo por entorno
	RPS       float64       `env:"RPS" default:"2"`      // consultas por segundo de esta réplica
	Timeout   time.Duration `env:"TIMEOUT" default:"3s"` // CLI-NF2

	// Circuit breaker: fallos seguidos que lo abren y pausa antes de probar.
	BreakerFallos int           `env:"BREAKER_FALLOS" default:"5"`
	BreakerPausa  time.Duration `env:"BREAKER_PAUSA" default:"30s"`
}

// Nuevo arma el adaptador de cfg.Proveedor. entorno es SV_ENV: fuera de local
// exige https, para no mandar el token en claro ni usar el simulador.
func Nuevo(cfg Config, entorno string) (aplicacion.ConsultaContribuyente, error) {
	switch cfg.Proveedor {
	case ProveedorNinguno, "":
		return aplicacion.SinConsulta{}, nil
	case ProveedorAPI:
		return NuevaAPI(cfg, entorno)
	}
	return nil, fmt.Errorf("consulta: SV_CONSULTA_PROVEEDOR %q: se espera %s o %s", cfg.Proveedor, ProveedorNinguno, ProveedorAPI)
}

// API: adaptador HTTP.
type API struct {
	cfg      Config
	base     string
	http     *http.Client
	limite   *rate.Limiter
	breaker  *breaker
	ahora    func() time.Time
	tracer   trace.Tracer
	duracion metric.Float64Histogram
	errores  metric.Int64Counter
}

// NuevaAPI valida la configuración; no llama al proveedor.
func NuevaAPI(cfg Config, entorno string) (*API, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, errors.New("consulta: SV_CONSULTA_URL debe ser una URL http(s) sin usuario ni parámetros")
	}
	if u.Scheme == "http" && entorno != "local" {
		return nil, fmt.Errorf("consulta: SV_CONSULTA_URL debe ser https con SV_ENV=%q", entorno)
	}
	if cfg.Token == "" {
		return nil, errors.New("consulta: falta SV_CONSULTA_TOKEN")
	}
	if !(cfg.RPS > 0) || math.IsInf(cfg.RPS, 0) || cfg.Timeout <= 0 || cfg.BreakerFallos < 1 || cfg.BreakerPausa <= 0 {
		return nil, errors.New("consulta: RPS, TIMEOUT, BREAKER_FALLOS y BREAKER_PAUSA deben ser positivos")
	}
	m := otel.Meter(instrumentacion)
	dur, err := m.Float64Histogram("clientes_consulta_externa_duracion", metric.WithUnit("s"),
		metric.WithDescription("Duración de la consulta de RUC al proveedor, por resultado"))
	if err != nil {
		return nil, fmt.Errorf("consulta: métrica: %w", err)
	}
	errs, err := m.Int64Counter("clientes_consulta_externa_errores",
		metric.WithDescription("Consultas de RUC que fallaron, por tipo"))
	if err != nil {
		return nil, fmt.Errorf("consulta: métrica: %w", err)
	}
	return &API{
		cfg: cfg, base: strings.TrimRight(cfg.URL, "/"),
		// Sin otelhttp a propósito: guardaría la URL, con el RUC, en la traza.
		http: &http.Client{
			Transport:     http.DefaultTransport.(*http.Transport).Clone(),
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		limite:  rate.NewLimiter(rate.Limit(cfg.RPS), max(1, int(cfg.RPS))),
		breaker: &breaker{umbral: cfg.BreakerFallos, pausa: cfg.BreakerPausa, ahora: time.Now},
		ahora:   time.Now, tracer: otel.Tracer(instrumentacion), duracion: dur, errores: errs,
	}, nil
}

// Configurada es siempre true.
func (*API) Configurada() bool { return true }

// Consultar pide el RUC, que debe ser válido. Espera su turno del límite de
// tasa mientras ctx lo permita; el deadline del proveedor corre aparte.
func (a *API) Consultar(ctx context.Context, ruc string) (dominio.Contribuyente, error) {
	if !a.breaker.permitir() {
		return dominio.Contribuyente{}, aplicacion.ErrProveedorEnPausa
	}
	if err := a.limite.Wait(ctx); err != nil {
		a.breaker.soltar()
		if errors.Is(ctx.Err(), context.Canceled) {
			return dominio.Contribuyente{}, ctx.Err()
		}
		return dominio.Contribuyente{}, fmt.Errorf("%w: límite de tasa propio", aplicacion.ErrProveedorEnPausa)
	}

	cctx, span := a.tracer.Start(ctx, "consulta.ruc", trace.WithSpanKind(trace.SpanKindClient))
	defer span.End()
	inicio := time.Now()
	x, tipo, err := a.pedir(cctx, ruc)
	if err != nil && errors.Is(ctx.Err(), context.Canceled) { // lo canceló quien la pidió: no es del proveedor
		a.breaker.soltar()
		return dominio.Contribuyente{}, ctx.Err()
	}

	var pausa pausaPedida
	switch {
	case errors.As(err, &pausa):
		a.breaker.abrir(time.Duration(pausa))
		err = fmt.Errorf("%w: 429 del proveedor", aplicacion.ErrProveedorEnPausa)
	default:
		a.breaker.resultado(err == nil || errors.Is(err, aplicacion.ErrNoFigura))
	}
	mctx := context.WithoutCancel(ctx)
	a.duracion.Record(mctx, time.Since(inicio).Seconds(), metric.WithAttributes(attribute.String("resultado", tipo)))
	span.SetAttributes(attribute.String("resultado", tipo))
	if err != nil && !errors.Is(err, aplicacion.ErrNoFigura) {
		a.errores.Add(mctx, 1, metric.WithAttributes(attribute.String("tipo", tipo)))
		span.SetStatus(codes.Error, tipo)
		slog.WarnContext(ctx, "consulta de RUC fallida", slog.String("tipo", tipo))
	}
	return x, err
}

// pausaPedida por el proveedor (429).
type pausaPedida time.Duration

func (pausaPedida) Error() string { return "429" }

// respuesta del proveedor: solo lo que se usa.
type respuesta struct {
	RazonSocial string `json:"razon_social"`
	Numero      string `json:"numero_documento"`
	Estado      string `json:"estado"`
	Condicion   string `json:"condicion"`
	Direccion   string `json:"direccion"`
	Ubigeo      string `json:"ubigeo"`
}

// pedir hace una llamada. tipo es la etiqueta de métricas y logs: ok,
// no_figura, tiempo, red, respuesta, limite o http_<estado>.
func (a *API) pedir(ctx context.Context, ruc string) (x dominio.Contribuyente, tipo string, err error) {
	ctx, cancel := context.WithTimeout(ctx, a.cfg.Timeout)
	defer cancel()
	fallo := func(tipo string) (dominio.Contribuyente, string, error) {
		return dominio.Contribuyente{}, tipo, fmt.Errorf("%w: %s", aplicacion.ErrProveedor, tipo)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.base+"/v1/sunat/ruc?"+url.Values{"numero": {ruc}}.Encode(), nil)
	if err != nil {
		return fallo("red")
	}
	req.Header.Set("Authorization", "Bearer "+a.cfg.Token)
	req.Header.Set("Accept", "application/json")
	res, err := a.http.Do(req) //nolint:gosec // G704: URL de la configuración
	if err != nil {
		return fallo(tipoRed(err)) // sin envolver err: lleva la URL con el RUC
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxRespuesta))
	if err != nil {
		return fallo(tipoRed(err))
	}
	switch {
	case res.StatusCode == http.StatusTooManyRequests:
		return dominio.Contribuyente{}, "limite", pausaPedida(a.retryAfter(res.Header.Get("Retry-After")))
	case noFigura(res.StatusCode, b):
		return dominio.Contribuyente{}, "no_figura", aplicacion.ErrNoFigura
	case res.StatusCode != http.StatusOK:
		return fallo("http_" + strconv.Itoa(res.StatusCode))
	}
	var j respuesta
	if err := json.Unmarshal(b, &j); err != nil || strings.TrimSpace(j.Numero) != ruc {
		return fallo("respuesta")
	}
	x, ok := dominio.NuevoContribuyente(ruc, j.RazonSocial, j.Direccion, j.Ubigeo, j.Condicion, j.Estado, a.ahora().UTC().Truncate(time.Microsecond))
	if !ok {
		return fallo("respuesta")
	}
	return x, "ok", nil
}

// noFigura: el proveedor no documenta la respuesta a un RUC inexistente (R397).
// Se acepta 422 ("ruc no valido": el nuestro ya pasó el dígito verificador) o
// 404, y solo con un mensaje en JSON: un 404 de otro origen (URL mal
// configurada) es un fallo y no debe borrar la condición de los clientes.
func noFigura(estado int, cuerpo []byte) bool {
	if estado != http.StatusNotFound && estado != http.StatusUnprocessableEntity {
		return false
	}
	var m struct {
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	return json.Unmarshal(cuerpo, &m) == nil && strings.Contains(strings.ToLower(m.Message+" "+m.Error), "ruc")
}

// retryAfter lee segundos o una fecha HTTP.
func (a *API) retryAfter(v string) time.Duration {
	d := pausaPorDefecto
	if s, err := strconv.Atoi(v); err == nil {
		d = time.Duration(min(s, int(pausaMaxima/time.Second))) * time.Second
	} else if t, err := http.ParseTime(v); err == nil {
		d = t.Sub(a.ahora())
	}
	return min(max(d, time.Second), pausaMaxima)
}

func tipoRed(err error) string {
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ne) && ne.Timeout() {
		return "tiempo"
	}
	return "red"
}
