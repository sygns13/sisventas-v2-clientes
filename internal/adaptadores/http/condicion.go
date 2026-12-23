package httpapi

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
)

// condicionJSON = CondicionSunatCambio del contrato.
type condicionJSON struct {
	CondicionSunat      *string `json:"condicionSunat"`
	EstadoContribuyente *string `json:"estadoContribuyente"`
}

// PUT /clientes/{id}/condicion-sunat, con If-Match.
func (h handlers) registrarCondicion(w http.ResponseWriter, r *http.Request) {
	id, err := idRecurso(r)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	version, err := leerIfMatch(r)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	var j condicionJSON
	if err := leerJSON(w, r, &j); err != nil {
		escribirError(w, r, err)
		return
	}
	errs := dominio.Errores{}
	obligatorios(errs, map[string]bool{"condicionSunat": j.CondicionSunat == nil})
	if err := errs.Err(); err != nil {
		escribirError(w, r, err)
		return
	}
	c, err := h.cli.RegistrarCondicion(r.Context(), actor(r), id, version, *j.CondicionSunat, j.EstadoContribuyente)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	escribirJSON(w, r, http.StatusOK, c.Version, aplicacion.VistaCliente(c))
}

// POST /clientes/{id}/condicion-sunat/actualizar → 202: consulta el trabajador.
func (h handlers) pedirCondicion(w http.ResponseWriter, r *http.Request) {
	id, err := idRecurso(r)
	if err == nil {
		err = h.cli.PedirCondicion(r.Context(), id)
	}
	if err != nil {
		escribirError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// GET /contribuyentes/{ruc}: prellenado del formulario.
func (h handlers) contribuyente(w http.ResponseWriter, r *http.Request) {
	x, err := h.cli.Contribuyente(r.Context(), chi.URLParam(r, "ruc"))
	if err != nil {
		escribirError(w, r, err)
		return
	}
	escribirJSON(w, r, http.StatusOK, 0, aplicacion.VistaContribuyente(x))
}

// sinRutaEnTraza reemplaza url.path del tramo del servidor por el patrón: el
// RUC de una persona natural contiene su DNI (CLI-NF3).
func sinRutaEnTraza(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		trace.SpanFromContext(r.Context()).SetAttributes(attribute.String("url.path", Prefijo+rutaContribuyente))
		next.ServeHTTP(w, r)
	})
}
