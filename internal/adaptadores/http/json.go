package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/problem"

	"github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
)

const maxCuerpo = 64 << 10

var reIfMatch = regexp.MustCompile(`^"([1-9][0-9]{0,8})"$`)

// errPeticion: petición mal formada (400): JSON roto, sin If-Match…
type errPeticion string

func (e errPeticion) Error() string { return string(e) }

// leerJSON decodifica el cuerpo en v sin admitir campos desconocidos
// (additionalProperties: false del contrato): tenantId, credito… → 422.
func leerJSON(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCuerpo))
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if err == nil {
		if dec.More() {
			return errPeticion("El cuerpo debe tener un solo objeto JSON.")
		}
		if _, err := dec.Token(); !errors.Is(err, io.EOF) {
			return errPeticion("El cuerpo debe tener un solo objeto JSON.")
		}
		return nil
	}
	var tipo *json.UnmarshalTypeError
	var mbe *http.MaxBytesError
	switch {
	case errors.As(err, &tipo) && tipo.Field != "":
		return dominio.Validacion(tipo.Field, "Tipo de dato inválido.")
	case errors.As(err, &mbe):
		return &problem.Problem{Status: http.StatusRequestEntityTooLarge, Detail: "El cuerpo de la petición es demasiado grande."}
	}
	if campo, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
		campo, _ = strconv.Unquote(campo)
		return dominio.Validacion(campo, "Campo no permitido.")
	}
	return errPeticion("El cuerpo no es un JSON válido.")
}

// obligatorios agrega "Es obligatorio." a cada campo nil.
func obligatorios(errs dominio.Errores, campos map[string]bool) {
	for campo, falta := range campos {
		if falta {
			errs.Agregar(campo, "Es obligatorio.")
		}
	}
}

// leerIfMatch lee la versión de If-Match: "<version>" (design §3.1).
func leerIfMatch(r *http.Request) (int, error) {
	v := r.Header.Get("If-Match")
	if v == "" {
		return 0, errPeticion(`Falta la cabecera If-Match con la versión del recurso (p. ej. "3").`)
	}
	m := reIfMatch.FindStringSubmatch(v)
	if m == nil {
		return 0, errPeticion(`If-Match debe ser la versión entre comillas (p. ej. "3").`)
	}
	n, _ := strconv.Atoi(m[1])
	return n, nil
}

// idRecurso lee {id}; un id que no es UUID no existe (404).
func idRecurso(r *http.Request) (uuid.UUID, error) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		return uuid.Nil, dominio.ErrNoEncontrado
	}
	return id, nil
}

func etag(version int) string { return fmt.Sprintf("%q", strconv.Itoa(version)) }

// escribirJSON responde v con ETag de la versión; sin él si version es 0.
func escribirJSON(w http.ResponseWriter, r *http.Request, estado, version int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if version != 0 {
		w.Header().Set("ETag", etag(version))
	}
	w.WriteHeader(estado)
	if _, err := w.Write(b); err != nil {
		slog.DebugContext(r.Context(), "escribir respuesta", slog.Any("error", err))
	}
}

// escribirError traduce los errores de dominio a RFC 9457.
func escribirError(w http.ResponseWriter, r *http.Request, err error) {
	var val *dominio.ErrValidacion
	var dup *dominio.ErrDocumentoDuplicado
	var pet errPeticion
	var prob *problem.Problem
	switch {
	case errors.As(err, &val):
		problem.Write(w, r, datosInvalidos(val.Campos))
	case errors.As(err, &dup):
		p := datosInvalidos(map[string][]string{"numeroDocumento": {"Ya existe un cliente con ese documento."}})
		if dup.ClienteID != uuid.Nil {
			p = p.With("clienteId", dup.ClienteID)
		}
		problem.Write(w, r, p)
	case errors.Is(err, dominio.ErrInmutable):
		p := problem.New(http.StatusUnprocessableEntity, "\"Clientes varios\" no se puede modificar ni desactivar.")
		p.Title = "Cliente inmutable"
		problem.Write(w, r, p)
	case errors.Is(err, dominio.ErrNoEsRUC):
		p := problem.New(http.StatusUnprocessableEntity, "Solo los clientes con RUC tienen condición SUNAT.")
		p.Title = "El documento no es un RUC"
		problem.Write(w, r, p)
	case errors.Is(err, aplicacion.ErrNoFigura):
		problem.Write(w, r, problem.NotFound("El RUC no figura en el padrón de SUNAT."))
	case errors.Is(err, aplicacion.ErrSinProveedor):
		problem.Write(w, r, problem.New(http.StatusServiceUnavailable,
			"La consulta de RUC no está configurada: registre los datos a mano."))
	case errors.Is(err, aplicacion.ErrProveedor), errors.Is(err, aplicacion.ErrProveedorEnPausa):
		problem.Write(w, r, problem.New(http.StatusServiceUnavailable,
			"La consulta de RUC no está disponible: registre los datos a mano o reintente en unos minutos."))
	case errors.Is(err, dominio.ErrRequiereCredito):
		problem.Write(w, r, problem.Forbidden(
			"El cliente tiene línea de crédito: cambiar su documento requiere el permiso de crédito."))
	case errors.As(err, &pet):
		problem.Write(w, r, problem.BadRequest(string(pet)))
	case errors.Is(err, dominio.ErrNoEncontrado):
		problem.Write(w, r, problem.NotFound("Recurso no encontrado."))
	case errors.Is(err, dominio.ErrVersion):
		problem.Write(w, r, problem.New(http.StatusPreconditionFailed,
			"El recurso cambió desde que lo leyó (If-Match): vuelva a cargarlo."))
	case errors.As(err, &prob):
		problem.Write(w, r, prob)
	default:
		problem.Write(w, r, problem.Internal(err))
	}
}

func datosInvalidos(campos map[string][]string) *problem.Problem {
	p := problem.New(http.StatusUnprocessableEntity, "Revise los campos marcados.").With("errors", campos)
	p.Title = "Datos inválidos"
	return p
}
