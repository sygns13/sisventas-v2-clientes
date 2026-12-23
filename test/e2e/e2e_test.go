//go:build e2e

// Prueba de punta a punta contra el stack local (task e2e): Traefik (HTTPS,
// ForwardAuth con authz) → servicio (JWT validado otra vez) → outbox → relay
// → NATS → consumidor, la traza completa en Tempo y la latencia p95 del
// outbox medida dentro de la red Docker (R86).
//
// Requiere la identidad levantada con la semilla de T4 (en ../identidad:
// `task up` y `task k6 -- semilla.js`) y el servicio levantado (task up). Los
// tokens son reales (login PKCE con libs-go/auth/testkit/kc). Lee del entorno
// (el Taskfile carga ../plataforma/.env): SV_DOMINIO, SV_HTTPS_PORT,
// SV_PG_PORT, SV_PG_CLIENTES_APP_PASSWORD, SV_PG_CLIENTES_RELAY_PASSWORD,
// SV_IDP_ADMIN_USER y SV_IDP_ADMIN_PASSWORD.
package e2e_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sygns13/sisventas-v2-libs-go/auth/testkit/kc"
)

const (
	svc         = "clientes"
	subject     = "sv.clientes.ping_registrado.v1"
	pingsMedida = 100 // pings para la latencia p95 del outbox
)

func env(t *testing.T, k, def string) string {
	t.Helper()
	if v := os.Getenv(k); v != "" {
		return v
	}
	if def == "" {
		t.Fatalf("falta la variable %s (¿task e2e desde el repo del servicio?)", k)
	}
	return def
}

// cliente HTTPS que resuelve *.<dominio> a 127.0.0.1 (Windows no resuelve
// *.localhost fuera del navegador). El certificado de mkcert es de confianza.
func cliente(t *testing.T) *http.Client {
	puerto := env(t, "SV_HTTPS_PORT", "443")
	d := &net.Dialer{Timeout: 5 * time.Second}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return d.DialContext(ctx, network, net.JoinHostPort("127.0.0.1", puerto))
	}
	return &http.Client{Transport: tr, Timeout: 15 * time.Second}
}

type respuesta struct {
	estado int
	cab    http.Header
	cuerpo []byte
}

func pedir(t *testing.T, c *http.Client, metodo, url string, cab map[string]string, cuerpo string) respuesta {
	t.Helper()
	r, err := pedirErr(t.Context(), c, metodo, url, cab, cuerpo)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// pedirErr no llama a t.Fatal: se puede usar desde otras goroutines.
func pedirErr(ctx context.Context, c *http.Client, metodo, url string, cab map[string]string, cuerpo string) (respuesta, error) {
	req, err := http.NewRequestWithContext(ctx, metodo, url, strings.NewReader(cuerpo))
	if err != nil {
		return respuesta{}, err
	}
	for k, v := range cab {
		req.Header.Set(k, v)
	}
	res, err := c.Do(req)
	if err != nil {
		return respuesta{}, err
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		return respuesta{}, err
	}
	return respuesta{res.StatusCode, res.Header, b}, nil
}

func azarHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func dsn(t *testing.T, rol string) string {
	pass := env(t, "SV_PG_"+strings.ToUpper(svc)+"_"+strings.ToUpper(rol)+"_PASSWORD", "")
	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(svc+"_"+rol, pass),
		Host:     net.JoinHostPort("127.0.0.1", env(t, "SV_PG_PORT", "56432")),
		Path:     svc,
		RawQuery: "sslmode=disable",
	}
	return u.String()
}

func conectar(t *testing.T, rol string) *pgx.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	c, err := pgx.Connect(ctx, dsn(t, rol))
	if err != nil {
		t.Fatalf("conectar como %s_%s (¿SV_PUBLICAR_PUERTOS=1?): %v", svc, rol, err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

func esperar(t *testing.T, plazo time.Duration, cond func() (bool, string)) {
	t.Helper()
	limite := time.Now().Add(plazo)
	for {
		ok, estado := cond()
		if ok {
			return
		}
		if time.Now().After(limite) {
			t.Fatalf("no se cumplió en %s: %s", plazo, estado)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func TestE2E(t *testing.T) {
	dominio := env(t, "SV_DOMINIO", "sisventas.localhost")
	base := "https://app." + dominio + "/api/" + svc + "/pings"
	c := cliente(t)
	traceID := azarHex(16)

	// 0. Sin token: 401 en el borde (authz), sin llegar al servicio.
	if r := pedir(t, c, http.MethodPost, base, map[string]string{"Content-Type": "application/json"}, `{"mensaje":"e2e"}`); r.estado != http.StatusUnauthorized ||
		r.cab.Get("Content-Type") != "application/problem+json" || !strings.HasPrefix(r.cab.Get("WWW-Authenticate"), "Bearer") {
		t.Fatalf("POST sin token = %d %q, se esperaba 401 RFC 9457", r.estado, r.cab.Get("WWW-Authenticate"))
	}

	// Tokens reales: vendedor de la empresa A y admin de la B (semilla de T4).
	idp := kc.Nuevo(t, "https://auth."+dominio+"/realms/sisventas", c)
	tokA, tokB := idp.Token(t, kc.VendA), idp.Token(t, kc.AdminB)
	tenantID := kc.TenantA.String()
	bearerA := "Bearer " + tokA

	app := conectar(t, "app")
	if _, err := app.Exec(t.Context(), "SELECT set_config('app.tenant_id', $1, false)", tenantID); err != nil {
		t.Fatal(err)
	}
	total := func() int64 {
		var n int64
		err := app.QueryRow(t.Context(), "SELECT total FROM contadores WHERE tenant_id = $1", tenantID).Scan(&n)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			t.Fatal(err)
		}
		return n
	}
	inicial := total() // la empresa A es fija: se mide la diferencia

	// 1. POST por Traefik con traceparent propio (Traefik continúa la traza).
	cab := map[string]string{
		"Authorization":   bearerA,
		"Idempotency-Key": uuid.NewString(),
		"Content-Type":    "application/json",
		"traceparent":     "00-" + traceID + "-" + azarHex(8) + "-01",
	}
	r := pedir(t, c, http.MethodPost, base, cab, `{"mensaje":"e2e"}`)
	if r.estado != http.StatusCreated {
		t.Fatalf("POST = %d %s", r.estado, r.cuerpo)
	}
	var p struct {
		PingID uuid.UUID `json:"pingId"`
	}
	if err := json.Unmarshal(r.cuerpo, &p); err != nil {
		t.Fatal(err)
	}

	// 2. Reintento idempotente: misma respuesta.
	r2 := pedir(t, c, http.MethodPost, base, cab, `{"mensaje":"e2e"}`)
	if r2.estado != http.StatusCreated || r2.cab.Get("Idempotent-Replayed") != "true" || string(r2.cuerpo) != string(r.cuerpo) {
		t.Fatalf("reintento: %d replayed=%q", r2.estado, r2.cab.Get("Idempotent-Replayed"))
	}

	// 3. GET bajo RLS: token de la empresa A 200; de la B 404. Un X-Tenant-Id
	// del cliente no cambia la empresa (IDN-R2).
	if r := pedir(t, c, http.MethodGet, base+"/"+p.PingID.String(), map[string]string{"Authorization": bearerA}, ""); r.estado != http.StatusOK {
		t.Fatalf("GET = %d %s", r.estado, r.cuerpo)
	}
	if r := pedir(t, c, http.MethodGet, base+"/"+p.PingID.String(), map[string]string{"Authorization": "Bearer " + tokB}, ""); r.estado != http.StatusNotFound {
		t.Fatalf("GET con token de otra empresa = %d, se esperaba 404", r.estado)
	}
	if r := pedir(t, c, http.MethodGet, base+"/"+p.PingID.String(), map[string]string{
		"Authorization": "Bearer " + tokB, "X-Tenant-Id": tenantID,
	}, ""); r.estado != http.StatusNotFound {
		t.Fatalf("GET con token de B y X-Tenant-Id de A = %d, se esperaba 404", r.estado)
	}

	// 4. El consumidor incrementó el contador del tenant una sola vez.
	esperar(t, 15*time.Second, func() (bool, string) {
		n := total() - inicial
		return n == 1, fmt.Sprintf("contador = +%d", n)
	})

	// 5. Traza completa en Tempo (vía Grafana).
	t.Run("traza en Tempo", func(t *testing.T) { verificarTraza(t, c, dominio, traceID) })

	// 6. Latencia p95 del outbox (INSERT → PubAck) dentro de la red Docker.
	t.Run("latencia del outbox", func(t *testing.T) { medirOutbox(t, c, base, bearerA) })
	esperar(t, 15*time.Second, func() (bool, string) {
		n := total() - inicial
		return n == 1+pingsMedida, fmt.Sprintf("contador = +%d, se esperaba +%d", n, 1+pingsMedida)
	})
}

// verificarTraza espera la traza traceID en Tempo y exige los tramos de
// Traefik, HTTP, outbox (create), relay (publish) y consumidor (process).
func verificarTraza(t *testing.T, c *http.Client, dominio, traceID string) {
	u := "https://grafana." + dominio + "/api/datasources/proxy/uid/tempo/api/v2/traces/" + traceID
	requeridos := []string{
		"traefik:", // cualquier tramo del servicio traefik
		svc + ":POST /api/" + svc + "/pings",
		svc + ":" + subject + " create",
		svc + ":" + subject + " publish",
		svc + ":" + subject + " process",
	}
	var tramos []string
	esperar(t, 60*time.Second, func() (bool, string) {
		r := pedir(t, c, http.MethodGet, u, nil, "")
		if r.estado != http.StatusOK {
			return false, fmt.Sprintf("Tempo respondió %d", r.estado)
		}
		var err error
		if tramos, err = leerTramos(r.cuerpo); err != nil {
			return false, err.Error()
		}
		var faltan []string
		for _, req := range requeridos {
			if !slices.ContainsFunc(tramos, func(s string) bool { return strings.HasPrefix(s, req) }) {
				faltan = append(faltan, req)
			}
		}
		return len(faltan) == 0, fmt.Sprintf("faltan %v; hay %v", faltan, tramos)
	})
	t.Logf("traza %s: %d tramos: %v", traceID, len(tramos), tramos)
}

type atributo struct {
	Key   string `json:"key"`
	Value struct {
		StringValue string `json:"stringValue"`
	} `json:"value"`
}

type lotes []struct {
	Resource struct {
		Attributes []atributo `json:"attributes"`
	} `json:"resource"`
	ScopeSpans []struct {
		Spans []struct {
			Name string `json:"name"`
		} `json:"spans"`
	} `json:"scopeSpans"`
}

// leerTramos devuelve "servicio:nombre" de cada tramo (OTLP JSON de Tempo).
func leerTramos(b []byte) ([]string, error) {
	var v struct {
		Trace struct {
			ResourceSpans lotes `json:"resourceSpans"`
		} `json:"trace"`
		Batches lotes `json:"batches"` // API v1
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, err
	}
	var out []string
	for _, rs := range append(v.Trace.ResourceSpans, v.Batches...) {
		servicio := ""
		for _, a := range rs.Resource.Attributes {
			if a.Key == "service.name" {
				servicio = a.Value.StringValue
			}
		}
		for _, ss := range rs.ScopeSpans {
			for _, s := range ss.Spans {
				out = append(out, servicio+":"+s.Name)
			}
		}
	}
	return out, nil
}

// medirOutbox registra pingsMedida pings y calcula el p95 de publicado_en -
// creado_en (reloj de PostgreSQL) con el rol _relay. Meta PLT-NF3: < 1 s.
func medirOutbox(t *testing.T, c *http.Client, base, bearer string) {
	ids := make([]uuid.UUID, pingsMedida)
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	errs := make(chan error, pingsMedida)
	for i := range pingsMedida {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			r, err := pedirErr(t.Context(), c, http.MethodPost, base, map[string]string{
				"Authorization": bearer, "Idempotency-Key": uuid.NewString(), "Content-Type": "application/json",
			}, fmt.Sprintf(`{"mensaje":"medida %d"}`, i))
			if err != nil {
				errs <- err
				return
			}
			var p struct {
				PingID uuid.UUID `json:"pingId"`
			}
			if r.estado != http.StatusCreated || json.Unmarshal(r.cuerpo, &p) != nil {
				errs <- fmt.Errorf("POST %d = %d %s", i, r.estado, r.cuerpo)
				return
			}
			ids[i] = p.PingID
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	relay := conectar(t, "relay")
	esperar(t, 30*time.Second, func() (bool, string) {
		var pend int
		err := relay.QueryRow(t.Context(), `SELECT count(*) FROM outbox
			WHERE (payload->>'subject')::uuid = ANY($1) AND publicado_en IS NULL`, ids).Scan(&pend)
		if err != nil {
			t.Fatal(err)
		}
		return pend == 0, fmt.Sprintf("%d sin publicar", pend)
	})
	var p50, p95, max float64
	err := relay.QueryRow(t.Context(), `SELECT
			percentile_cont(0.5)  WITHIN GROUP (ORDER BY ms),
			percentile_cont(0.95) WITHIN GROUP (ORDER BY ms),
			max(ms)
		FROM (SELECT extract(epoch FROM publicado_en - creado_en) * 1000 AS ms FROM outbox
		      WHERE (payload->>'subject')::uuid = ANY($1)) l`, ids).Scan(&p50, &p95, &max)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("outbox → PubAck (%d eventos, red Docker): p50 %.1f ms, p95 %.1f ms, máx %.1f ms", pingsMedida, p50, p95, max)
	if p95 >= 1000 {
		t.Errorf("p95 %.1f ms ≥ 1 s (PLT-NF3)", p95)
	}
}
