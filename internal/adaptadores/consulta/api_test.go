package consulta

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
	"github.com/sygns13/sisventas-v2-clientes/internal/simulador"
)

func config(url string) Config {
	return Config{
		Proveedor: ProveedorAPI, URL: url, Token: simulador.Token, RPS: 1000, Timeout: 200 * time.Millisecond,
		BreakerFallos: 3, BreakerPausa: time.Minute,
	}
}

// montar sirve h y devuelve el adaptador con un reloj que mueve la prueba y el conteo de llamadas.
func montar(t *testing.T, h http.Handler) (a *API, reloj *time.Time, llamadas *atomic.Int64) {
	t.Helper()
	llamadas = &atomic.Int64{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		llamadas.Add(1)
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	a, err := NuevaAPI(config(srv.URL+"/"), "local")
	if err != nil {
		t.Fatal(err)
	}
	ahora := time.Now()
	a.ahora = func() time.Time { return ahora }
	a.breaker.ahora = a.ahora
	return a, &ahora, llamadas
}

func responde(estado int, cuerpo string, cab ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		for i := 0; i+1 < len(cab); i += 2 {
			w.Header().Set(cab[i], cab[i+1])
		}
		w.WriteHeader(estado)
		_, _ = w.Write([]byte(cuerpo))
	}
}

func TestConsultar_Simulador(t *testing.T) {
	a, ahora, _ := montar(t, simulador.Nuevo(simulador.Token))
	for caso, want := range map[string]struct {
		cond   dominio.CondicionSunat
		estado string
		err    error
	}{
		"77": {dominio.Habido, "ACTIVO", nil}, "01": {dominio.NoHabido, "ACTIVO", nil}, "02": {dominio.Desconocido, "ACTIVO", nil},
		"03": {dominio.Habido, "BAJA DE OFICIO", nil}, "04": {err: aplicacion.ErrNoFigura}, "50": {err: aplicacion.ErrProveedor},
		"99": {err: aplicacion.ErrProveedor}, // más lento que el deadline
	} {
		ruc := simulador.RUC(1, caso)
		x, err := a.Consultar(t.Context(), ruc)
		if !errors.Is(err, want.err) {
			t.Errorf("%s: %v", caso, err)
			continue
		}
		if err == nil && (x.RUC != ruc || x.Condicion != want.cond || *x.Estado != want.estado || *x.Direccion != "AV. SIMULADA NRO 123" ||
			*x.Ubigeo != "150101" || !strings.HasPrefix(x.RazonSocial, "EMPRESA SIMULADA") || !x.ConsultadoEn.Equal(ahora.Truncate(time.Microsecond))) {
			t.Errorf("%s: %+v", caso, x)
		}
	}
}

func TestConsultar_Respuestas(t *testing.T) {
	const ruc = "20131312955"
	for nombre, c := range map[string]struct {
		h   http.HandlerFunc
		err error
	}{
		"RUC no válido según el proveedor":  {responde(422, `{"message": "ruc no valido"}`), aplicacion.ErrNoFigura},
		"404 de otro servidor":              {responde(404, `404 page not found`), aplicacion.ErrProveedor},
		"404 en JSON que no habla del RUC":  {responde(404, `{"message":"no Route matched"}`), aplicacion.ErrProveedor},
		"400":                               {responde(400, `{"error": "Invalid request"}`), aplicacion.ErrProveedor},
		"token inválido":                    {responde(401, `{}`), aplicacion.ErrProveedor},
		"redirección (no reenvía el token)": {responde(302, ``, "Location", "/otra"), aplicacion.ErrProveedor},
		"200 que no es JSON":                {responde(200, `<html>`), aplicacion.ErrProveedor},
		"200 de otro RUC":                   {responde(200, `{"razon_social":"X","numero_documento":"20100047218"}`), aplicacion.ErrProveedor},
		"200 sin razón social":              {responde(200, `{"numero_documento":"20131312955"}`), aplicacion.ErrProveedor},
		"200 mínimo":                        {responde(200, `{"razon_social":"X","numero_documento":"20131312955"}`), nil},
		"429":                               {responde(429, ``), aplicacion.ErrProveedorEnPausa},
	} {
		t.Run(nombre, func(t *testing.T) {
			a, _, n := montar(t, c.h)
			if _, err := a.Consultar(t.Context(), ruc); !errors.Is(err, c.err) || n.Load() != 1 {
				t.Fatalf("%v (%d llamadas)", err, n.Load())
			}
		})
	}
	// Lo que recibe el proveedor.
	a, _, _ := montar(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.String() != "/v1/sunat/ruc?numero="+ruc || r.Header.Get("Authorization") != "Bearer "+simulador.Token || r.Header.Get("Traceparent") != "" {
			t.Errorf("%s %s %v", r.Method, r.URL, r.Header)
		}
		responde(200, `{"razon_social":"X","numero_documento":"20131312955"}`)(w, r)
	}))
	if _, err := a.Consultar(t.Context(), ruc); err != nil {
		t.Fatal(err)
	}
}

// Breaker: se abre tras los fallos seguidos, deja de llamar, prueba una vez y se cierra.
func TestConsultar_Breaker(t *testing.T) {
	var caido atomic.Bool
	caido.Store(true)
	sim := simulador.Nuevo(simulador.Token)
	a, ahora, n := montar(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if caido.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		sim.ServeHTTP(w, r)
	}))
	ruc := simulador.RUC(1, "77")
	paso := func(want error, llamadas int64) {
		t.Helper()
		if _, err := a.Consultar(t.Context(), ruc); !errors.Is(err, want) || n.Load() != llamadas {
			t.Fatalf("%v (%d llamadas), se esperaba %v (%d)", err, n.Load(), want, llamadas)
		}
	}
	for i := range int64(3) {
		paso(aplicacion.ErrProveedor, i+1)
	}
	paso(aplicacion.ErrProveedorEnPausa, 3) // abierto
	*ahora = ahora.Add(time.Minute)
	paso(aplicacion.ErrProveedor, 4)        // medio abierto: la prueba falla
	paso(aplicacion.ErrProveedorEnPausa, 4) // y vuelve a abrirse
	*ahora = ahora.Add(time.Minute)
	caido.Store(false)
	paso(nil, 5)
	paso(nil, 6)
	// "No figura" es una respuesta: pone en cero los fallos.
	caido.Store(true)
	paso(aplicacion.ErrProveedor, 7)
	paso(aplicacion.ErrProveedor, 8)
	caido.Store(false)
	if _, err := a.Consultar(t.Context(), simulador.RUC(1, "04")); !errors.Is(err, aplicacion.ErrNoFigura) {
		t.Fatal(err)
	}
	caido.Store(true)
	paso(aplicacion.ErrProveedor, 10)
	paso(aplicacion.ErrProveedor, 11)
	paso(aplicacion.ErrProveedor, 12)
	paso(aplicacion.ErrProveedorEnPausa, 12)
}

// 429: nadie más llama hasta que pase Retry-After.
func TestConsultar_RetryAfter(t *testing.T) {
	a, ahora, n := montar(t, simulador.Nuevo(simulador.Token))
	if _, err := a.Consultar(t.Context(), simulador.RUC(1, "29")); !errors.Is(err, aplicacion.ErrProveedorEnPausa) {
		t.Fatal(err)
	}
	if _, err := a.Consultar(t.Context(), simulador.RUC(1, "77")); !errors.Is(err, aplicacion.ErrProveedorEnPausa) || n.Load() != 1 {
		t.Fatal(err, n.Load())
	}
	*ahora = ahora.Add(2 * time.Second)
	if _, err := a.Consultar(t.Context(), simulador.RUC(1, "77")); err != nil {
		t.Fatal(err)
	}
	for v, want := range map[string]time.Duration{
		"": time.Minute, "x": time.Minute, "0": time.Second, "-5": time.Second, "30": 30 * time.Second, "999999999999": time.Hour,
		ahora.Add(90 * time.Second).UTC().Format(http.TimeFormat): 90 * time.Second,
	} {
		if got := a.retryAfter(v); (want - got).Abs() > time.Second { // la fecha HTTP no lleva fracciones
			t.Errorf("Retry-After %q: %s, se esperaba %s", v, got, want)
		}
	}
}

// Límite de tasa propio: espera el turno, y si no alcanza el plazo no llama.
func TestConsultar_LimiteDeTasa(t *testing.T) {
	a, _, n := montar(t, simulador.Nuevo(simulador.Token))
	a.limite.SetLimit(5)
	a.limite.SetBurst(1)
	ruc := simulador.RUC(1, "77")
	inicio := time.Now()
	for range 3 {
		if _, err := a.Consultar(t.Context(), ruc); err != nil {
			t.Fatal(err)
		}
	}
	if d := time.Since(inicio); d < 350*time.Millisecond {
		t.Errorf("3 consultas a 5 por segundo en %s", d)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := a.Consultar(ctx, ruc); !errors.Is(err, aplicacion.ErrProveedorEnPausa) || n.Load() != 3 {
		t.Fatal(err, n.Load())
	}
}

// Una petición cancelada por quien la pidió no cuenta contra el proveedor ni deja trabada la prueba del breaker.
func TestConsultar_Cancelada(t *testing.T) {
	a, ahora, _ := montar(t, simulador.Nuevo(simulador.Token))
	a.breaker.fallos, a.breaker.abiertoHasta = 3, *ahora // toca probar
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(30*time.Millisecond, cancel)
	if _, err := a.Consultar(ctx, simulador.RUC(1, "99")); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if a.breaker.fallos != 3 || a.breaker.probando {
		t.Fatalf("%+v", a.breaker)
	}
	if _, err := a.Consultar(t.Context(), simulador.RUC(1, "77")); err != nil {
		t.Fatal(err)
	}
}

// CLI-NF3: ni el error ni el log llevan el RUC ni el token. No es paralela: cambia el logger global.
func TestConsultar_SinDatosEnErrores(t *testing.T) {
	var buf bytes.Buffer
	previo := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(previo) })
	a, _, _ := montar(t, simulador.Nuevo(simulador.Token))
	lento := simulador.RUC(1, "99")
	_, errLento := a.Consultar(t.Context(), lento)
	a.base = "http://127.0.0.1:1"
	_, errRed := a.Consultar(t.Context(), lento)
	for tipo, err := range map[string]error{"tiempo": errLento, "red": errRed} {
		if !errors.Is(err, aplicacion.ErrProveedor) || !strings.HasSuffix(err.Error(), tipo) {
			t.Errorf("%s: %v", tipo, err)
		}
		if s := err.Error() + buf.String(); strings.Contains(s, lento) || strings.Contains(s, "Bearer") || !strings.Contains(buf.String(), "tipo="+tipo) {
			t.Errorf("%s", s)
		}
	}
}

func TestNuevo(t *testing.T) {
	if p, err := Nuevo(Config{Proveedor: ProveedorNinguno}, "prod"); err != nil || p.Configurada() {
		t.Fatal(p, err)
	}
	if p, err := Nuevo(config("https://api.example"), "prod"); err != nil || !p.Configurada() {
		t.Fatal(p, err)
	}
	for nombre, cambiar := range map[string]func(*Config){
		"proveedor desconocido": func(c *Config) { c.Proveedor = "otro" },
		"sin URL":               func(c *Config) { c.URL = "" },
		"http fuera de local":   func(c *Config) { c.URL = "http://simulador-ruc:8080" },
		"URL con credenciales":  func(c *Config) { c.URL = "https://u:p@api.example" },
		"URL con parámetros":    func(c *Config) { c.URL = "https://api.example?token=x" },
		"sin token":             func(c *Config) { c.Token = "" },
		"RPS 0":                 func(c *Config) { c.RPS = 0 },
		"sin deadline":          func(c *Config) { c.Timeout = 0 },
		"breaker 0":             func(c *Config) { c.BreakerFallos = 0 },
	} {
		c := config("https://api.example")
		cambiar(&c)
		if _, err := Nuevo(c, "prod"); err == nil || strings.Contains(err.Error(), "u:p") {
			t.Errorf("%s: %v", nombre, err)
		}
	}
}
