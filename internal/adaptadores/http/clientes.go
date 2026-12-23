package httpapi

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/auth"

	"github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
	"github.com/sygns13/sisventas-v2-clientes/internal/permisos"
)

// Clientes son los casos de uso que exponen estas rutas (*aplicacion.Servicio).
type Clientes interface {
	Crear(ctx context.Context, actor aplicacion.Actor, d dominio.DatosCliente) (dominio.Cliente, error)
	Modificar(ctx context.Context, actor aplicacion.Actor, id uuid.UUID, version int, d dominio.DatosCliente) (dominio.Cliente, error)
	AsignarCredito(ctx context.Context, actor aplicacion.Actor, id uuid.UUID, version int, linea dominio.Dinero, bloqueado bool) (dominio.Cliente, error)
	CambiarEstado(ctx context.Context, actor aplicacion.Actor, id uuid.UUID, activo bool) error
	RegistrarCondicion(ctx context.Context, actor aplicacion.Actor, id uuid.UUID, version int, condicion string, estado *string) (dominio.Cliente, error)
	PedirCondicion(ctx context.Context, id uuid.UUID) error
	Contribuyente(ctx context.Context, ruc string) (dominio.Contribuyente, error)
}

type handlers struct {
	cli Clientes
}

// actor: sub del token y si tiene clientes:credito. Las rutas van después de
// auth.HTTPMiddleware, así que el principal siempre está.
func actor(r *http.Request) aplicacion.Actor {
	p, _ := auth.FromContext(r.Context())
	return aplicacion.Actor{Sub: p.Sub, Credito: p.Puede(permisos.Credito)}
}

// clienteJSON = ClienteDatos del contrato. Punteros: distinguir "falta" de "vacío".
type clienteJSON struct {
	TipoDocumento   *string  `json:"tipoDocumento"`
	NumeroDocumento *string  `json:"numeroDocumento"`
	Nombre          *string  `json:"nombre"`
	NombreComercial *string  `json:"nombreComercial"`
	Direccion       *string  `json:"direccion"`
	Ubigeo          *string  `json:"ubigeo"`
	Correos         []string `json:"correos"`
	Telefono        *string  `json:"telefono"`
}

func leerCliente(w http.ResponseWriter, r *http.Request) (dominio.DatosCliente, error) {
	var j clienteJSON
	if err := leerJSON(w, r, &j); err != nil {
		return dominio.DatosCliente{}, err
	}
	errs := dominio.Errores{}
	obligatorios(errs, map[string]bool{
		"tipoDocumento": j.TipoDocumento == nil, "numeroDocumento": j.NumeroDocumento == nil, "nombre": j.Nombre == nil,
	})
	if err := errs.Err(); err != nil {
		return dominio.DatosCliente{}, err
	}
	return dominio.DatosCliente{
		Documento: dominio.Documento{Tipo: *j.TipoDocumento, Numero: *j.NumeroDocumento}, Nombre: *j.Nombre,
		NombreComercial: j.NombreComercial, Direccion: j.Direccion, Ubigeo: j.Ubigeo, Correos: j.Correos, Telefono: j.Telefono,
	}, nil
}

// POST /clientes, con Idempotency-Key.
func (h handlers) crear(w http.ResponseWriter, r *http.Request) {
	d, err := leerCliente(w, r)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	c, err := h.cli.Crear(r.Context(), actor(r), d)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	w.Header().Set("Location", Prefijo+rutaClientes+"/"+c.ID.String())
	escribirJSON(w, r, http.StatusCreated, c.Version, aplicacion.VistaCliente(c))
}

// PUT /clientes/{id}, con If-Match.
func (h handlers) modificar(w http.ResponseWriter, r *http.Request) {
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
	d, err := leerCliente(w, r)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	c, err := h.cli.Modificar(r.Context(), actor(r), id, version, d)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	escribirJSON(w, r, http.StatusOK, c.Version, aplicacion.VistaCliente(c))
}

// creditoJSON = CreditoCambio del contrato.
type creditoJSON struct {
	LineaCredito     *string `json:"lineaCredito"`
	CreditoBloqueado *bool   `json:"creditoBloqueado"`
}

// PUT /clientes/{id}/credito, con If-Match.
func (h handlers) credito(w http.ResponseWriter, r *http.Request) {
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
	var j creditoJSON
	if err := leerJSON(w, r, &j); err != nil {
		escribirError(w, r, err)
		return
	}
	errs := dominio.Errores{}
	obligatorios(errs, map[string]bool{"lineaCredito": j.LineaCredito == nil, "creditoBloqueado": j.CreditoBloqueado == nil})
	var linea dominio.Dinero
	if j.LineaCredito != nil {
		if linea, err = dominio.ParseDinero(*j.LineaCredito); err != nil {
			errs.Agregar("lineaCredito", "Debe ser un monto en soles, 0 o más, con hasta 2 decimales.")
		}
	}
	if err := errs.Err(); err != nil {
		escribirError(w, r, err)
		return
	}
	c, err := h.cli.AsignarCredito(r.Context(), actor(r), id, version, linea, *j.CreditoBloqueado)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	escribirJSON(w, r, http.StatusOK, c.Version, aplicacion.VistaCliente(c))
}

// POST /clientes/{id}/activar y …/desactivar → 204 (idempotente).
func (h handlers) estado(activo bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := idRecurso(r)
		if err == nil {
			err = h.cli.CambiarEstado(r.Context(), actor(r), id, activo)
		}
		if err != nil {
			escribirError(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
