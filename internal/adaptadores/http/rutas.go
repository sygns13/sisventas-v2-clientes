// Package httpapi expone los comandos REST del servicio
// (contratos/openapi/clientes.v1.yaml) con errores RFC 9457.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/httpx"
	"github.com/sygns13/sisventas-v2-libs-go/problem"

	"github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
)

// Prefijo de las rutas detrás de Traefik (PathPrefix /api/clientes).
const Prefijo = "/api/clientes"

// maxCuerpo de un comando JSON.
const maxCuerpo = 64 << 10

// Casos de uso que usan los handlers.
type Casos interface {
	Registrar(ctx context.Context, mensaje string) (dominio.Ping, error)
	Obtener(ctx context.Context, id uuid.UUID) (dominio.Ping, error)
}

// Opciones de las rutas.
type Opciones struct {
	// Autenticacion: auth.HTTPMiddleware(verificador) (obligatorio). Valida
	// el JWT aunque la petición no venga por Traefik (ADR-019) y deja el
	// tenant del token en el contexto.
	Autenticacion func(http.Handler) http.Handler
	// Idempotencia: middleware Idempotency-Key (idem.Middleware) para los comandos.
	Idempotencia func(http.Handler) http.Handler
}

// Rutas registra las rutas del servicio en r (httpx.NewServer).
func Rutas(c Casos, opt Opciones) func(r chi.Router) {
	if opt.Autenticacion == nil {
		panic("httpapi: falta Opciones.Autenticacion (auth.HTTPMiddleware)")
	}
	h := handlers{c: c}
	return func(r chi.Router) {
		r.Route(Prefijo, func(r chi.Router) {
			r.Use(opt.Autenticacion, RequiereEmpresa)
			r.Group(func(r chi.Router) {
				if opt.Idempotencia != nil {
					r.Use(opt.Idempotencia)
				}
				r.Post("/pings", h.registrar)
			})
			r.Get("/pings/{pingId}", h.obtener)
		})
	}
}

type handlers struct{ c Casos }

type registrarPing struct {
	Mensaje *string `json:"mensaje"`
}

type pingJSON struct {
	PingID       uuid.UUID `json:"pingId"`
	Mensaje      string    `json:"mensaje"`
	RegistradoEn time.Time `json:"registradoEn"`
}

func aJSON(p dominio.Ping) pingJSON {
	return pingJSON{PingID: p.ID, Mensaje: p.Mensaje, RegistradoEn: p.RegistradoEn}
}

func (h handlers) registrar(w http.ResponseWriter, r *http.Request) {
	var cmd registrarPing
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCuerpo))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cmd); err != nil || dec.More() {
		problem.Write(w, r, problem.BadRequest("El cuerpo no es un JSON válido para este comando."))
		return
	}
	if cmd.Mensaje == nil {
		problem.Write(w, r, problem.Validation("Datos inválidos.", map[string]string{"mensaje": "obligatorio"}))
		return
	}
	p, err := h.c.Registrar(r.Context(), *cmd.Mensaje)
	if errors.Is(err, dominio.ErrMensajeInvalido) {
		problem.Write(w, r, problem.Validation("Datos inválidos.",
			map[string]string{"mensaje": "entre 1 y 200 caracteres"}))
		return
	}
	if err != nil {
		problem.Write(w, r, err)
		return
	}
	w.Header().Set("Location", Prefijo+"/pings/"+p.ID.String())
	httpx.WriteJSON(w, http.StatusCreated, aJSON(p))
}

func (h handlers) obtener(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "pingId"))
	if err != nil {
		problem.Write(w, r, problem.NotFound("Ping no encontrado."))
		return
	}
	p, err := h.c.Obtener(r.Context(), id)
	if errors.Is(err, aplicacion.ErrNoEncontrado) {
		problem.Write(w, r, problem.NotFound("Ping no encontrado."))
		return
	}
	if err != nil {
		problem.Write(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, aJSON(p))
}
