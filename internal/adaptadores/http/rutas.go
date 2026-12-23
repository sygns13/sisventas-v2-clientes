// Package httpapi expone los comandos REST del servicio
// (contratos/openapi/clientes.v1.yaml, design §3.1) con errores RFC 9457.
// Los endpoints llegan en T4, T5 y T6.
package httpapi

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/sygns13/sisventas-v2-libs-go/problem"
)

// Prefijo de las rutas detrás de Traefik (PathPrefix /api/clientes).
const Prefijo = "/api/clientes"

// Opciones de las rutas.
type Opciones struct {
	// Autenticacion: auth.HTTPMiddleware(verificador) (obligatorio). Valida
	// el JWT aunque la petición no venga por Traefik (ADR-019) y deja el
	// tenant del token en el contexto.
	Autenticacion func(http.Handler) http.Handler
	// Idempotencia: middleware Idempotency-Key (idem.Middleware) para las altas.
	Idempotencia func(http.Handler) http.Handler
}

// Rutas registra las rutas del servicio en r (httpx.NewServer). Todo lo que
// cuelga de Prefijo exige JWT válido y empresa activa (RequiereEmpresa).
func Rutas(opt Opciones) func(r chi.Router) {
	if opt.Autenticacion == nil {
		panic("httpapi: falta Opciones.Autenticacion (auth.HTTPMiddleware)")
	}
	return func(r chi.Router) {
		r.Route(Prefijo, func(r chi.Router) {
			r.Use(opt.Autenticacion, RequiereEmpresa)
			// Sin endpoints todavía: cualquier ruta autenticada responde 404. Ruta
			// comodín (no r.NotFound, que chi atiende sin pasar por los middlewares).
			r.HandleFunc("/*", func(w http.ResponseWriter, r *http.Request) {
				problem.Write(w, r, problem.NotFound("Recurso no encontrado."))
			})
		})
	}
}
