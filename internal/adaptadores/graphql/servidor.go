// Package graphqlapi expone el subgrafo de lectura de Clientes (design §3.3,
// ADR-008; Federation v2.5 con gqlgen). Lo compone el router Cosmo
// (13-graphql-lectura); el servicio lo sirve en POST /graphql
// (httpapi.RutaGraphQL, sin ruta de Traefik: solo lo llama el router), detrás de
// auth.HTTPMiddleware y httpapi.RequiereEmpresa. El router no decide permisos:
// cada consulta y cada entidad verifica clientes:leer, y el tenant sale siempre
// del token (CLI-R6).
//
// Errores (R165): mensaje enmascarado y extensions.code estable
// (UNAUTHENTICATED, FORBIDDEN, BAD_USER_INPUT, NOT_FOUND, INTERNAL); los de
// validación de la consulta conservan los de gqlgen.
//
// Las consultas y sus variables llevan datos personales: no registrarlas en
// logs ni trazas (CLI-NF3).
package graphqlapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/99designs/gqlgen/graphql"
	"github.com/99designs/gqlgen/graphql/handler"
	"github.com/99designs/gqlgen/graphql/handler/extension"
	"github.com/99designs/gqlgen/graphql/handler/lru"
	"github.com/99designs/gqlgen/graphql/handler/transport"
	"github.com/google/uuid"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/gqlerror"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
	"github.com/sygns13/sisventas-v2-libs-go/datos"

	"github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/graphql/generado"
	"github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/graphql/modelo"
	"github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
	"github.com/sygns13/sisventas-v2-clientes/internal/permisos"
)

// Códigos de extensions.code.
const (
	CodigoNoAutenticado = "UNAUTHENTICATED"
	CodigoProhibido     = "FORBIDDEN"
	CodigoEntrada       = "BAD_USER_INPUT"
	CodigoNoEncontrado  = "NOT_FOUND"
	CodigoInterno       = "INTERNAL"
)

// Handler del subgrafo sobre las consultas. Va detrás de la autenticación
// (httpapi.Opciones.GraphQL). Solo POST (el router no usa GET); con
// introspección (servicio interno, R228): los límites de profundidad y costo
// los pone el router.
func Handler(c *aplicacion.Consultas) http.Handler {
	srv := handler.New(generado.NewExecutableSchema(generado.Config{Resolvers: &Resolver{c: c}}))
	srv.AddTransport(transport.POST{})
	srv.SetQueryCache(lru.New[*ast.QueryDocument](1000))
	srv.Use(extension.Introspection{})
	srv.SetErrorPresenter(presentar)
	srv.SetRecoverFunc(func(ctx context.Context, p any) error {
		slog.ErrorContext(ctx, "pánico en un resolver", slog.Any("panico", p))
		return errPanico
	})
	return conTipos(c, srv)
}

var errPanico = errors.New("graphql: pánico")

// tipos lee el catálogo 06 (13 filas) una sola vez por petición, y solo si la
// consulta lo pide: no hay N+1 ni hace falta un DataLoader.
type tipos struct {
	c         *aplicacion.Consultas
	una       sync.Once
	porCodigo map[string]*aplicacion.TipoDocumento
	err       error
}

type claveTipos struct{}

func conTipos(c *aplicacion.Consultas, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), claveTipos{}, &tipos{c: c})))
	})
}

// tipoDocumento del catálogo. Si no existe es un error interno (lo impide la FK).
func tipoDocumento(ctx context.Context, codigo string) (*aplicacion.TipoDocumento, error) {
	t, ok := ctx.Value(claveTipos{}).(*tipos)
	if !ok {
		return nil, errors.New("graphql: petición sin catálogo de tipos")
	}
	t.una.Do(func() {
		t.err = errPanico // queda si TiposDocumento entra en pánico
		ts, err := t.c.TiposDocumento(ctx)
		t.porCodigo = make(map[string]*aplicacion.TipoDocumento, len(ts))
		for i := range ts {
			t.porCodigo[ts[i].Codigo] = &ts[i]
		}
		t.err = err
	})
	if t.err != nil {
		return nil, t.err
	}
	if x := t.porCodigo[codigo]; x != nil {
		return x, nil
	}
	return nil, fmt.Errorf("graphql: tipo de documento %q fuera del catálogo 06", codigo)
}

// presentar enmascara los errores de los resolvers (R165). Los de la
// consulta (sintaxis, validación, argumentos) no tienen causa y vienen de
// gqlgen con su código: se dejan.
func presentar(ctx context.Context, err error) *gqlerror.Error {
	g := graphql.DefaultErrorPresenter(ctx, err)
	if g.Err == nil {
		if _, ok := g.Extensions["code"]; ok || g.Message != "" {
			return g
		}
	}
	codigo, mensaje := clasificar(g.Err)
	if codigo == CodigoInterno {
		slog.ErrorContext(ctx, "error en el subgrafo", slog.String("ruta", g.Path.String()), slog.Any("error", g.Err))
	}
	return &gqlerror.Error{
		Message: mensaje, Path: g.Path, Locations: g.Locations,
		Extensions: map[string]any{"code": codigo},
	}
}

func clasificar(err error) (codigo, mensaje string) {
	var val *dominio.ErrValidacion
	switch {
	case errors.Is(err, auth.ErrSinPrincipal):
		return CodigoNoAutenticado, "Falta el token (Authorization: Bearer)."
	case errors.Is(err, auth.ErrSinEmpresa), errors.Is(err, datos.ErrSinTenant):
		return CodigoProhibido, "Esta operación requiere una empresa activa."
	case errors.Is(err, auth.ErrPermiso):
		return CodigoProhibido, "No tiene permiso para esta operación."
	case errors.Is(err, dominio.ErrNoEncontrado):
		return CodigoNoEncontrado, "Recurso no encontrado."
	case errors.As(err, &val):
		return CodigoEntrada, mensajeValidacion(val)
	}
	return CodigoInterno, "Error interno."
}

// mensajeValidacion: "campo: mensaje; …" (el router solo deja pasar code
// en extensions; los campos van en el mensaje).
func mensajeValidacion(v *dominio.ErrValidacion) string {
	partes := make([]string, 0, len(v.Campos))
	for c, ms := range v.Campos {
		partes = append(partes, c+": "+strings.Join(ms, " "))
	}
	slices.Sort(partes)
	return strings.Join(partes, "; ")
}

// leer: clientes:leer, en cada consulta y en _entities (requirements §5.1).
func leer(ctx context.Context) error { return auth.Autorizar(ctx, permisos.Leer) }

func valor(p *int, def int) int {
	if p == nil {
		return def
	}
	return *p
}

// opcional: nil, sin error, si el cliente no existe en el tenant.
func opcional(v aplicacion.ClienteVista, err error) (*modelo.Cliente, error) {
	if errors.Is(err, dominio.ErrNoEncontrado) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &modelo.Cliente{ClienteVista: v}, nil
}

// porIDs lee los clientes con una sola consulta y devuelve uno por id, en su
// orden; nil si no existe en el tenant o el id no es un UUID.
func (r *Resolver) porIDs(ctx context.Context, ids []string) ([]*modelo.Cliente, error) {
	claves := make([]uuid.UUID, len(ids)) // uuid.Nil = inválido: no hay cliente con ese id
	pedir := make([]uuid.UUID, 0, len(ids))
	for i, id := range ids {
		if u, err := uuid.Parse(id); err == nil {
			claves[i] = u
			pedir = append(pedir, u)
		}
	}
	vs, err := r.c.PorIDs(ctx, pedir)
	if err != nil {
		return nil, err
	}
	porID := make(map[uuid.UUID]*modelo.Cliente, len(vs))
	for _, c := range modelo.DeClientes(vs) {
		porID[c.ID] = c
	}
	out := make([]*modelo.Cliente, len(ids))
	for i, k := range claves {
		out[i] = porID[k]
	}
	return out, nil
}
