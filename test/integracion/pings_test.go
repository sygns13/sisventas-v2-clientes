// Integración con PostgreSQL y NATS en Testcontainers (libs-go/testkit):
// HTTP (JWT del IdP falso de libs-go/auth/testkit) → BD (RLS) → outbox →
// relay → JetStream → consumidor → contador. Se omite con -short.
package integracion_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
	authkit "github.com/sygns13/sisventas-v2-libs-go/auth/testkit"
	"github.com/sygns13/sisventas-v2-libs-go/datos"
	"github.com/sygns13/sisventas-v2-libs-go/eventos"
	"github.com/sygns13/sisventas-v2-libs-go/httpx"
	"github.com/sygns13/sisventas-v2-libs-go/idem"
	"github.com/sygns13/sisventas-v2-libs-go/tenant"
	"github.com/sygns13/sisventas-v2-libs-go/testkit"

	httpapi "github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/http"
	natsapi "github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/nats"
	"github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/pg"
	"github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/pg/sqlc"
	"github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-clientes/migrations"
)

func TestPings_DeHTTPAlConsumidor(t *testing.T) {
	bd := testkit.Postgres(t).BD(t)
	bd.Migrar(t, migrations.FS)
	poolApp := testkit.Pool(t, bd.App)
	poolRelay := testkit.Pool(t, bd.Relay)

	n := testkit.NATS(t)
	_, jsRelay := n.Conectar(t)
	_, jsCons := n.Conectar(t)
	testkit.CrearStreams(t, jsRelay, "clientes")

	ctx, cancel := context.WithCancel(context.Background())
	hecho := make(chan struct{}, 2)
	t.Cleanup(func() { cancel(); <-hecho; <-hecho })
	go func() { _ = eventos.RunRelay(ctx, poolRelay, jsRelay, eventos.RelayOpts{}); hecho <- struct{}{} }()
	go func() { _ = natsapi.ConsumirContador(ctx, jsCons, poolApp); hecho <- struct{}{} }()

	idp := authkit.NuevoIdP(t)
	v, err := auth.NewVerifier(t.Context(), idp.Config())
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(httpx.Handler(httpx.Config{}, httpapi.Rutas(
		aplicacion.NuevoServicio(pg.NuevoPings(poolApp)),
		httpapi.Opciones{Autenticacion: auth.HTTPMiddleware(v), Idempotencia: idem.Middleware(poolApp, idem.Opciones{})})))
	t.Cleanup(srv.Close)
	base := srv.URL + httpapi.Prefijo + "/pings"
	tA, tB := testkit.TenantA, testkit.TenantB
	tokA := idp.Firmar(idp.Usuario(tA, "vendedor"))
	tokB := idp.Firmar(idp.Usuario(tB, "vendedor"))

	// Registrar y repetir con la misma Idempotency-Key: misma respuesta, un solo ping.
	clave := uuid.NewString()
	r1, c1 := pedir(t, http.MethodPost, base, tokA, clave, `{"mensaje":"hola"}`)
	if r1.StatusCode != http.StatusCreated {
		t.Fatalf("POST = %d %s", r1.StatusCode, c1)
	}
	r2, c2 := pedir(t, http.MethodPost, base, tokA, clave, `{"mensaje":"hola"}`)
	if r2.StatusCode != http.StatusCreated || r2.Header.Get("Idempotent-Replayed") != "true" || c2 != c1 {
		t.Fatalf("reintento: %d replayed=%q cuerpo distinto=%v", r2.StatusCode, r2.Header.Get("Idempotent-Replayed"), c2 != c1)
	}
	if r, _ := pedir(t, http.MethodPost, base, tokA, "", `{"mensaje":"hola"}`); r.StatusCode != http.StatusBadRequest {
		t.Errorf("POST sin Idempotency-Key = %d, se esperaba 400", r.StatusCode)
	}
	var p struct {
		PingID uuid.UUID `json:"pingId"`
	}
	if err := json.Unmarshal([]byte(c1), &p); err != nil {
		t.Fatal(err)
	}

	// Lectura bajo RLS.
	if r, _ := pedir(t, http.MethodGet, base+"/"+p.PingID.String(), tokA, "", ""); r.StatusCode != http.StatusOK {
		t.Errorf("GET tenant A = %d, se esperaba 200", r.StatusCode)
	}
	if r, _ := pedir(t, http.MethodGet, base+"/"+p.PingID.String(), tokB, "", ""); r.StatusCode != http.StatusNotFound {
		t.Errorf("GET tenant B = %d, se esperaba 404 (RLS)", r.StatusCode)
	}

	// El consumidor procesa el evento una sola vez: contador del tenant A = 1.
	esperar(t, 15*time.Second, func() (bool, string) {
		total := contador(t, poolApp, tA)
		return total == 1, fmt.Sprintf("contador A = %d", total)
	})
	time.Sleep(500 * time.Millisecond) // un duplicado tardío sumaría aquí
	if total := contador(t, poolApp, tA); total != 1 {
		t.Errorf("contador A = %d, se esperaba 1", total)
	}
	if total := contador(t, poolApp, tB); total != 0 {
		t.Errorf("contador B = %d, se esperaba 0", total)
	}

	// El outbox quedó publicado.
	var pendientes int
	if err := poolRelay.QueryRow(t.Context(), `SELECT count(*) FROM outbox WHERE publicado_en IS NULL`).Scan(&pendientes); err != nil {
		t.Fatal(err)
	}
	if pendientes != 0 {
		t.Errorf("outbox con %d pendientes", pendientes)
	}
}

func pedir(t *testing.T, metodo, url, token, clave, cuerpo string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), metodo, url, strings.NewReader(cuerpo))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if clave != "" {
		req.Header.Set(idem.Cabecera, clave)
	}
	if cuerpo != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res, string(b)
}

func contador(t *testing.T, pool *pgxpool.Pool, tid uuid.UUID) int64 {
	t.Helper()
	var total int64
	ctx := tenant.With(t.Context(), tid)
	err := datos.InTenantTx(ctx, pool, func(tx pgx.Tx) error {
		var err error
		total, err = sqlc.New(tx).ObtenerContador(ctx, tid)
		return err
	})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	return total
}

// esperar reintenta cond hasta que devuelva true o venza el plazo.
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
		time.Sleep(100 * time.Millisecond)
	}
}
