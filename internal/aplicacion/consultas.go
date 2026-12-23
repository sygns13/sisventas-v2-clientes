package aplicacion

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
)

// Lecturas: puerto de solo lectura del subgrafo GraphQL (H-CLI-05). Las de
// clientes corren en una transacción del tenant del contexto (RLS, ADR-005),
// una por llamada; el catálogo de tipos no tiene tenant.
type Lecturas interface {
	// BuscarClientes devuelve la página, en orden de relevancia, y el total.
	BuscarClientes(ctx context.Context, f Filtro) ([]dominio.Cliente, int, error)
	// ClientesPorID: activos o no, sin orden garantizado; los que no existen
	// en el tenant se omiten.
	ClientesPorID(ctx context.Context, ids []uuid.UUID) ([]dominio.Cliente, error)
	// ClientePorDocumento ya normalizado, activo o no; dominio.ErrNoEncontrado si no hay.
	ClientePorDocumento(ctx context.Context, d dominio.Documento) (dominio.Cliente, error)
	// ClientesVarios del tenant; dominio.ErrNoEncontrado si aún no se creó.
	ClientesVarios(ctx context.Context) (dominio.Cliente, error)
	// TiposDocumento: catálogo SUNAT 06 completo, también los inactivos.
	TiposDocumento(ctx context.Context) ([]TipoDocumento, error)
}

// TipoDocumento: fila del catálogo SUNAT 06.
type TipoDocumento struct {
	Codigo, Abreviatura, Descripcion string
	LongitudMin, LongitudMax         *int
	SoloDigitos                      bool
}

// Filtro de una página ya validado. Texto es lo buscado, con los espacios
// simplificados; Palabras, sus palabras sin repetir (vacío = sin filtro).
type Filtro struct {
	Texto         string
	Palabras      []string
	Activo        *bool // nil = todos
	Limite, Desde int
}

// Paginación de clientes.
const (
	TamanoPredeterminado   = 20 // el del SDL
	TamanoMaximo           = 100
	buscarMaximo           = 500 // el campo buscable más largo: el nombre
	msgCaracteresInvalidos = "Tiene caracteres no permitidos."
)

// Consultas: casos de uso de lectura del subgrafo. Los permisos los verifica
// cada resolver; aquí, las reglas de paginación y búsqueda.
type Consultas struct{ l Lecturas }

// NuevasConsultas crea las consultas sobre el puerto.
func NuevasConsultas(l Lecturas) *Consultas { return &Consultas{l: l} }

// PedidoPagina: argumentos del listado, sin validar.
type PedidoPagina struct {
	Buscar         *string
	Activo         *bool
	Pagina, Tamano int
}

// filtro valida el pedido.
func (p PedidoPagina) filtro() (Filtro, error) {
	errs := dominio.Errores{}
	if p.Pagina < 0 || p.Pagina > math.MaxInt32 {
		errs.Agregar("pagina", "Debe ser 0 o mayor.")
	}
	if p.Tamano < 1 || p.Tamano > TamanoMaximo {
		errs.Agregar("tamano", fmt.Sprintf("Debe estar entre 1 y %d.", TamanoMaximo))
	}
	f := Filtro{Activo: p.Activo, Limite: p.Tamano, Desde: p.Pagina * p.Tamano, Palabras: []string{}}
	if p.Buscar != nil {
		f.Palabras = strings.Fields(*p.Buscar)
		f.Texto = strings.Join(f.Palabras, " ")
		slices.Sort(f.Palabras)
		f.Palabras = slices.Compact(f.Palabras)
	}
	switch {
	case utf8.RuneCountInString(f.Texto) > buscarMaximo:
		errs.Agregar("buscar", fmt.Sprintf("Máximo %d caracteres.", buscarMaximo))
	case strings.ContainsFunc(f.Texto, unicode.IsControl):
		errs.Agregar("buscar", msgCaracteresInvalidos)
	}
	return f, errs.Err()
}

// Clientes: página de clientes del tenant y su total (H-CLI-05, L5). Busca
// todas las palabras, en cualquier parte del número o del nombre, sin
// distinguir mayúsculas ni tildes.
func (c *Consultas) Clientes(ctx context.Context, p PedidoPagina) ([]ClienteVista, int, error) {
	f, err := p.filtro()
	if err != nil {
		return nil, 0, err
	}
	cs, total, err := c.l.BuscarClientes(ctx, f)
	return vistas(cs), total, err
}

// PorIDs lee clientes del tenant; los que no existen se omiten.
func (c *Consultas) PorIDs(ctx context.Context, ids []uuid.UUID) ([]ClienteVista, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	cs, err := c.l.ClientesPorID(ctx, ids)
	return vistas(cs), err
}

// PorDocumento busca por tipo y número, activo o no (L2). El número se
// normaliza, pero no se valida: puede haber inválidos migrados del legado.
func (c *Consultas) PorDocumento(ctx context.Context, tipo, numero string) (ClienteVista, error) {
	d := dominio.Documento{Tipo: tipo, Numero: numero}.Normalizar()
	if strings.ContainsFunc(d.Tipo+d.Numero, unicode.IsControl) {
		return ClienteVista{}, dominio.ErrNoEncontrado // PostgreSQL no guarda U+0000
	}
	x, err := c.l.ClientePorDocumento(ctx, d)
	return VistaCliente(x), err
}

// ClientesVarios: el cliente genérico del tenant (H-CLI-04).
func (c *Consultas) ClientesVarios(ctx context.Context) (ClienteVista, error) {
	x, err := c.l.ClientesVarios(ctx)
	return VistaCliente(x), err
}

// TiposDocumento: catálogo SUNAT 06.
func (c *Consultas) TiposDocumento(ctx context.Context) ([]TipoDocumento, error) {
	return c.l.TiposDocumento(ctx)
}

func vistas(cs []dominio.Cliente) []ClienteVista {
	out := make([]ClienteVista, 0, len(cs))
	for _, c := range cs {
		out = append(out, VistaCliente(c))
	}
	return out
}
