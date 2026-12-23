// Package httpapi expone los comandos REST del servicio
// (contratos/openapi/clientes.v1.yaml, design §3.1) con errores RFC 9457.
// Las lecturas van por el subgrafo GraphQL, en POST /graphql con la misma
// autenticación (Opciones.GraphQL).
package httpapi

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
	"github.com/sygns13/sisventas-v2-libs-go/problem"

	"github.com/sygns13/sisventas-v2-clientes/internal/permisos"
)

// Prefijo de las rutas detrás de Traefik (PathPrefix /api/clientes).
const Prefijo = "/api/clientes"

const (
	rutaClientes      = "/clientes"
	rutaContribuyente = "/contribuyentes/{ruc}"
)

// Opciones de las rutas (todas obligatorias).
type Opciones struct {
	// Autenticacion: auth.HTTPMiddleware(verificador). Valida el JWT aunque la
	// petición no venga por Traefik (ADR-019) y deja el tenant del token en el
	// contexto. La política va en el verificador (permisos.Politica()).
	Autenticacion func(http.Handler) http.Handler
	// Idempotencia: middleware Idempotency-Key (idem.Middleware) para las altas.
	Idempotencia func(http.Handler) http.Handler
	// Clientes: casos de uso (aplicacion.NuevoServicio).
	Clientes Clientes
	// GraphQL: subgrafo de lectura (graphqlapi.Handler), en POST RutaGraphQL.
	// Está fuera de Prefijo: Traefik no lo expone, solo lo llama el router.
	GraphQL http.Handler
}

// RutaGraphQL: routing_url del subgrafo en el supergrafo
// (http://clientes:8080/graphql).
const RutaGraphQL = "/graphql"

// Rutas registra las rutas del servicio en r (httpx.NewServer). Todo lo que
// cuelga de Prefijo exige JWT válido y empresa activa (RequiereEmpresa),
// incluso las rutas inexistentes (404) y los métodos no admitidos (405).
func Rutas(opt Opciones) func(r chi.Router) {
	switch {
	case opt.Autenticacion == nil:
		panic("httpapi: falta Opciones.Autenticacion (auth.HTTPMiddleware)")
	case opt.Idempotencia == nil:
		panic("httpapi: falta Opciones.Idempotencia (idem.Middleware)")
	case opt.Clientes == nil:
		panic("httpapi: falta Opciones.Clientes (aplicacion.NuevoServicio)")
	case opt.GraphQL == nil:
		panic("httpapi: falta Opciones.GraphQL (graphqlapi.Handler)")
	}
	h := handlers{cli: opt.Clientes}
	return func(r chi.Router) {
		r.With(opt.Autenticacion, RequiereEmpresa).Post(RutaGraphQL, opt.GraphQL.ServeHTTP)
		r.Route(Prefijo, func(r chi.Router) {
			r.Use(opt.Autenticacion, RequiereEmpresa)
			// Antes de las subrutas: chi copia el manejador a los subrouters.
			r.MethodNotAllowed(metodoNoAdmitido)

			// Sin DELETE (CLI-R5): 405.
			r.Route(rutaClientes, func(r chi.Router) {
				r.Group(func(r chi.Router) {
					r.Use(auth.Require(permisos.Editar))
					r.With(opt.Idempotencia).Post("/", h.crear)
					r.Put("/{id}", h.modificar)
					r.Post("/{id}/activar", h.estado(true))
					r.Post("/{id}/desactivar", h.estado(false))
					r.Post("/{id}/condicion-sunat/actualizar", h.pedirCondicion)
				})
				r.Group(func(r chi.Router) {
					r.Use(auth.Require(permisos.Credito))
					r.Put("/{id}/credito", h.credito)
					r.Put("/{id}/condicion-sunat", h.registrarCondicion)
				})
			})
			r.With(sinRutaEnTraza, auth.Require(permisos.Editar)).Get(rutaContribuyente, h.contribuyente)

			// En el subrouter de Prefijo, chi atiende NotFound después de sus
			// middlewares: una ruta desconocida también exige token.
			r.NotFound(func(w http.ResponseWriter, r *http.Request) {
				problem.Write(w, r, problem.NotFound("Recurso no encontrado."))
			})
		})
	}
}

func metodoNoAdmitido(w http.ResponseWriter, r *http.Request) {
	problem.Write(w, r, problem.New(http.StatusMethodNotAllowed, "Método no admitido en este recurso."))
}
