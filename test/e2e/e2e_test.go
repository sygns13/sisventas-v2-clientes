//go:build e2e

// Pruebas de punta a punta contra el stack local (task e2e, 05-clientes T9):
// Traefik (HTTPS, ForwardAuth con authz) → servicio (JWT validado otra vez) →
// BD, outbox y NATS. Aquí, el borde y el ciclo de vida de un cliente;
// flujo_test.go: RUC, condición SUNAT y GraphQL (la que corre la CI);
// snapshots_test.go: el comando de operador.
//
// Requiere `task up:clientes` en ../plataforma y la semilla de usuarios
// sintéticos (en ../identidad: `task k6 -- semilla.js`). Lee del entorno (el
// Taskfile carga ../plataforma/.env): SV_DOMINIO, SV_HTTPS_PORT, SV_PG_PORT,
// SV_PG_CLIENTES_APP_PASSWORD, SV_PG_CLIENTES_OWNER_PASSWORD, SV_IDP_ADMIN_USER y SV_IDP_ADMIN_PASSWORD.
package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sygns13/sisventas-v2-libs-go/auth/testkit/kc"
)

const svc = "clientes"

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

func TestE2E(t *testing.T) {
	dominio := env(t, "SV_DOMINIO", "sisventas.localhost")
	base := "https://app." + dominio + "/api/" + svc + "/clientes"
	c := cliente(t)

	// 1. Sin token: 401 en el borde (authz), sin llegar al servicio.
	if r := pedir(t, c, http.MethodGet, base, nil, ""); r.estado != http.StatusUnauthorized ||
		r.cab.Get("Content-Type") != "application/problem+json" || !strings.HasPrefix(r.cab.Get("WWW-Authenticate"), "Bearer") {
		t.Fatalf("GET sin token = %d %q, se esperaba 401 RFC 9457", r.estado, r.cab.Get("WWW-Authenticate"))
	}

	// 2. Token real (vendedor de la empresa A): pasa el borde y el servicio valida
	// el JWT. No hay lecturas por REST: 405 RFC 9457 del propio servicio.
	idp := kc.Nuevo(t, "https://auth."+dominio+"/realms/sisventas", c)
	aut := map[string]string{"Authorization": "Bearer " + idp.Token(t, kc.VendA), "Content-Type": "application/json"}
	con := func(k, v string) map[string]string {
		m := maps.Clone(aut)
		m[k] = v
		return m
	}
	r := pedir(t, c, http.MethodGet, base, aut, "")
	if r.estado != http.StatusMethodNotAllowed || r.cab.Get("Content-Type") != "application/problem+json" {
		t.Fatalf("GET con token = %d %s, se esperaba 405 del servicio", r.estado, r.cuerpo)
	}

	// 3. BD del stack migrada: catálogos con los conteos esperados (rol _app).
	app := conectar(t, "app")
	for tabla, esperado := range map[string]int{
		"tipos_documento_identidad": 13, "clientes": 0, // sin tenant, RLS no muestra filas
	} {
		var n int
		if err := app.QueryRow(t.Context(), "SELECT count(*) FROM "+tabla).Scan(&n); err != nil || n != esperado {
			t.Errorf("%s: %d filas (se esperan %d), err=%v", tabla, n, esperado, err)
		}
	}

	// 4. Alta, documento repetido, RUC inválido, modificación y desactivación.
	numero := "E2E" + strings.ToUpper(uuid.NewString()[:8]) // pasaporte: hasta 12, solo A-Z y 0-9
	defer limpiar(t, kc.TenantA, numero)
	cuerpo := func(tipo, numero, nombre string) string {
		return fmt.Sprintf(`{"tipoDocumento":%q,"numeroDocumento":%q,"nombre":%q}`, tipo, numero, nombre)
	}
	r = pedir(t, c, http.MethodPost, base, con("Idempotency-Key", numero), cuerpo("7", numero, "Cliente e2e"))
	var cli struct {
		ID             string `json:"id"`
		CondicionSunat string `json:"condicionSunat"`
	}
	if err := json.Unmarshal(r.cuerpo, &cli); err != nil || r.estado != http.StatusCreated || cli.CondicionSunat != "NO_APLICA" {
		t.Fatalf("alta = %d %s", r.estado, r.cuerpo)
	}
	r = pedir(t, c, http.MethodPost, base, con("Idempotency-Key", numero+"-2"), cuerpo("7", strings.ToLower(numero), "Otro"))
	if r.estado != http.StatusUnprocessableEntity || !strings.Contains(string(r.cuerpo), cli.ID) {
		t.Fatalf("repetido = %d %s", r.estado, r.cuerpo)
	}
	r = pedir(t, c, http.MethodPost, base, con("Idempotency-Key", numero+"-3"), cuerpo("6", "20131312954", "Otro"))
	if r.estado != http.StatusUnprocessableEntity {
		t.Fatalf("RUC inválido = %d %s", r.estado, r.cuerpo)
	}
	r = pedir(t, c, http.MethodPut, base+"/"+cli.ID, con("If-Match", `"1"`), cuerpo("7", numero, "Cliente e2e 2"))
	if r.estado != http.StatusOK || r.cab.Get("ETag") != `"2"` {
		t.Fatalf("PUT = %d %q %s", r.estado, r.cab.Get("ETag"), r.cuerpo)
	}
	if r = pedir(t, c, http.MethodPost, base+"/"+cli.ID+"/desactivar", aut, ""); r.estado != http.StatusNoContent {
		t.Fatalf("desactivar = %d %s", r.estado, r.cuerpo)
	}

	// 5. El relay publica los tres eventos en NATS.
	relay := conectar(t, "relay")
	for lim := time.Now().Add(15 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		var n int
		if err := relay.QueryRow(t.Context(),
			"SELECT count(*) FROM outbox WHERE payload->>'subject' = $1 AND publicado_en IS NOT NULL", cli.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 3 {
			break
		}
		if time.Now().After(lim) {
			t.Fatalf("%d eventos publicados, se esperaban 3", n)
		}
	}
}

// enTenant corre fn con el rol _owner y el tenant fijado (RLS forzada también
// para el owner).
func enTenant(ctx context.Context, t *testing.T, tid uuid.UUID, fn func(ctx context.Context, tx pgx.Tx) error) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return pgx.BeginFunc(ctx, conectar(t, "owner"), func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", tid.String()); err != nil {
			return err
		}
		return fn(ctx, tx)
	})
}

// limpiar borra el cliente de la prueba y la caché de su RUC. El outbox se
// queda.
func limpiar(t *testing.T, tid uuid.UUID, numero string) {
	t.Helper()
	err := enTenant(context.WithoutCancel(t.Context()), t, tid, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM clientes WHERE tenant_id = $1 AND numero_documento = $2", tid, numero); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "DELETE FROM cache_contribuyente WHERE ruc = $1", numero)
		return err
	})
	if err != nil {
		t.Errorf("limpiar: %v", err)
	}
}
