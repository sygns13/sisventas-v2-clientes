package httpapi_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
	authkit "github.com/sygns13/sisventas-v2-libs-go/auth/testkit"
	"github.com/sygns13/sisventas-v2-libs-go/httpx"
	"github.com/sygns13/sisventas-v2-libs-go/testkit"

	httpapi "github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/http"
)

// Todo lo que cuelga de /api/clientes exige JWT válido y empresa activa,
// aunque aún no haya endpoints (T4 a T6).
func TestRutas_AutenticacionAntesQueNada(t *testing.T) {
	idp := authkit.NuevoIdP(t)
	v, err := auth.NewVerifier(t.Context(), idp.Config())
	if err != nil {
		t.Fatal(err)
	}
	h := httpx.Handler(httpx.Config{}, httpapi.Rutas(httpapi.Opciones{Autenticacion: auth.HTTPMiddleware(v)}))

	for nombre, c := range map[string]struct {
		token string
		want  int
	}{
		"sin token":           {"", http.StatusUnauthorized},
		"clave no publicada":  {idp.FirmarNoPublicada(idp.Usuario(testkit.TenantA, "vendedor")), http.StatusUnauthorized},
		"platform-admin":      {idp.Firmar(idp.Plataforma()), http.StatusForbidden},
		"usuario con empresa": {idp.Firmar(idp.Usuario(testkit.TenantA, "empresa-admin")), http.StatusNotFound},
	} {
		t.Run(nombre, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, httpapi.Prefijo+"/clientes", nil)
			if c.token != "" {
				req.Header.Set("Authorization", "Bearer "+c.token)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != c.want {
				t.Fatalf("estado %d, se esperaba %d: %s", rec.Code, c.want, rec.Body)
			}
		})
	}
}

func TestRutas_SinAutenticacionEntraEnPanico(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("se esperaba pánico sin Opciones.Autenticacion")
		}
	}()
	httpapi.Rutas(httpapi.Opciones{})
}
