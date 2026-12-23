package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
	authkit "github.com/sygns13/sisventas-v2-libs-go/auth/testkit"
	"github.com/sygns13/sisventas-v2-libs-go/httpx"
	"github.com/sygns13/sisventas-v2-libs-go/tenant"

	httpapi "github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/http"
	"github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
)

// casosFalsos guarda los pings en memoria, por tenant.
type casosFalsos struct {
	pings map[uuid.UUID]map[uuid.UUID]dominio.Ping
}

func (f *casosFalsos) Registrar(ctx context.Context, mensaje string) (dominio.Ping, error) {
	p, err := dominio.NuevoPing(mensaje, time.Now())
	if err != nil {
		return p, err
	}
	tid, _ := tenant.From(ctx)
	if f.pings[tid] == nil {
		f.pings[tid] = map[uuid.UUID]dominio.Ping{}
	}
	f.pings[tid][p.ID] = p
	return p, nil
}

func (f *casosFalsos) Obtener(ctx context.Context, id uuid.UUID) (dominio.Ping, error) {
	tid, _ := tenant.From(ctx)
	p, ok := f.pings[tid][id]
	if !ok {
		return p, aplicacion.ErrNoEncontrado
	}
	return p, nil
}

// servidor con el verificador real de libs-go/auth contra el IdP falso del
// kit (los tokens se firman con sus claves).
func servidor(t *testing.T) (*authkit.IdP, http.Handler) {
	t.Helper()
	idp := authkit.NuevoIdP(t)
	v, err := auth.NewVerifier(t.Context(), idp.Config())
	if err != nil {
		t.Fatal(err)
	}
	c := &casosFalsos{pings: map[uuid.UUID]map[uuid.UUID]dominio.Ping{}}
	return idp, httpx.Handler(httpx.Config{}, httpapi.Rutas(c, httpapi.Opciones{Autenticacion: auth.HTTPMiddleware(v)}))
}

func pedir(t *testing.T, h http.Handler, metodo, url, token, cuerpo string, cab ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), metodo, url, strings.NewReader(cuerpo))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(cab); i += 2 {
		req.Header.Set(cab[i], cab[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func registrar(t *testing.T, h http.Handler, token string) uuid.UUID {
	t.Helper()
	rec := pedir(t, h, http.MethodPost, httpapi.Prefijo+"/pings", token, `{"mensaje":"hola"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST = %d %s", rec.Code, rec.Body)
	}
	var p struct {
		PingID       uuid.UUID `json:"pingId"`
		Mensaje      string    `json:"mensaje"`
		RegistradoEn time.Time `json:"registradoEn"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&p); err != nil {
		t.Fatal(err)
	}
	if p.Mensaje != "hola" || p.PingID == uuid.Nil || p.RegistradoEn.IsZero() {
		t.Fatalf("respuesta inesperada %+v", p)
	}
	if loc := rec.Header().Get("Location"); loc != httpapi.Prefijo+"/pings/"+p.PingID.String() {
		t.Errorf("Location = %q", loc)
	}
	return p.PingID
}

func TestRutas(t *testing.T) {
	idp, h := servidor(t)
	base := httpapi.Prefijo + "/pings"
	tokA := idp.Firmar(idp.Usuario(authkit.TenantA, "vendedor"))
	tokB := idp.Firmar(idp.Usuario(authkit.TenantB, "vendedor"))
	id := registrar(t, h, tokA)

	casos := []struct {
		nombre, metodo, url, token, cuerpo string
		cab                                []string
		estado                             int
	}{
		{"GET mismo tenant", http.MethodGet, base + "/" + id.String(), tokA, "", nil, http.StatusOK},
		{"GET otro tenant", http.MethodGet, base + "/" + id.String(), tokB, "", nil, http.StatusNotFound},
		// IDN-R2: el tenant sale del token, nunca de la cabecera del cliente.
		{"X-Tenant-Id ajeno se ignora", http.MethodGet, base + "/" + id.String(), tokA, "", []string{"X-Tenant-Id", authkit.TenantB.String()}, http.StatusOK},
		{"X-Tenant-Id sin token", http.MethodGet, base + "/" + id.String(), "", "", []string{"X-Tenant-Id", authkit.TenantA.String()}, http.StatusUnauthorized},
		{"GET id inválido", http.MethodGet, base + "/no-es-uuid", tokA, "", nil, http.StatusNotFound},
		{"sin token", http.MethodGet, base + "/" + id.String(), "", "", nil, http.StatusUnauthorized},
		{"platform-admin", http.MethodGet, base + "/" + id.String(), idp.Firmar(idp.Plataforma()), "", nil, http.StatusForbidden},
		{"cuenta de servicio", http.MethodPost, base, idp.Firmar(idp.Servicio("svc-facturacion")), `{"mensaje":"hola"}`, nil, http.StatusForbidden},
		{"JSON inválido", http.MethodPost, base, tokA, `{`, nil, http.StatusBadRequest},
		{"campo desconocido", http.MethodPost, base, tokA, `{"mensaje":"a","otro":1}`, nil, http.StatusBadRequest},
		{"sin mensaje", http.MethodPost, base, tokA, `{}`, nil, http.StatusUnprocessableEntity},
		{"mensaje vacío", http.MethodPost, base, tokA, `{"mensaje":""}`, nil, http.StatusUnprocessableEntity},
	}
	for _, c := range casos {
		t.Run(c.nombre, func(t *testing.T) {
			rec := pedir(t, h, c.metodo, c.url, c.token, c.cuerpo, c.cab...)
			if rec.Code != c.estado {
				t.Fatalf("estado = %d, se esperaba %d: %s", rec.Code, c.estado, rec.Body)
			}
			if c.estado >= 400 && rec.Header().Get("Content-Type") != "application/problem+json" {
				t.Errorf("Content-Type = %q, se esperaba application/problem+json", rec.Header().Get("Content-Type"))
			}
		})
	}
}

// Batería de seguridad de libs-go/auth (ADR-019 "Consecuencias") contra el
// GET y el POST: platform-admin → 403 (API de empresa) y tenant cruzado sin
// acceso a los datos ajenos (ADR-005).
func TestRutas_SuiteSeguridad(t *testing.T) {
	idp, h := servidor(t)
	valido := idp.Usuario(authkit.TenantA, "vendedor")
	id := registrar(t, h, idp.Firmar(valido))
	cruzado := func(t *testing.T, token string) {
		if rec := pedir(t, h, http.MethodGet, httpapi.Prefijo+"/pings/"+id.String(), token, ""); rec.Code != http.StatusNotFound {
			t.Fatalf("GET del ping de A con un token de B = %d, se esperaba 404", rec.Code)
		}
	}
	t.Run("GET", func(t *testing.T) {
		authkit.Suite{
			IdP: idp, Valido: valido, TenantCruzado: cruzado,
			Llamar: authkit.LlamadaHTTP(h, http.MethodGet, httpapi.Prefijo+"/pings/"+id.String()),
		}.Ejecutar(t)
	})
	t.Run("POST", func(t *testing.T) {
		// Sin cuerpo: un token aceptado llega al handler (400), uno rechazado no.
		authkit.Suite{
			IdP: idp, Valido: valido,
			Llamar: authkit.LlamadaHTTP(h, http.MethodPost, httpapi.Prefijo+"/pings"),
		}.Ejecutar(t)
	})
}

func TestRutas_SinAutenticacion(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("Rutas sin Autenticacion debía fallar al armar el router")
		}
	}()
	httpapi.Rutas(&casosFalsos{}, httpapi.Opciones{})
}
