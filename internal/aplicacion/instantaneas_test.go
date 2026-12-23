package aplicacion

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/tenant"

	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
)

var errBD = errors.New("BD caída")

// empresas es un doble de Instantaneas: los clientes de cada tenant, en orden
// de id.
type empresas struct {
	orden   []uuid.UUID
	de      map[uuid.UUID][]dominio.Cliente
	eventos []Evento
	abierta bool // hay una transacción en curso
	fallar  string
}

type empresaTx struct {
	e        *empresas
	clientes []dominio.Cliente
	nuevos   []Evento
}

func (e *empresas) agregar(cs []dominio.Cliente) uuid.UUID {
	id := uuid.New()
	if e.de == nil {
		e.de = map[uuid.UUID][]dominio.Cliente{}
	}
	e.de[id] = cs
	e.orden = append(e.orden, id)
	return id
}

func (e *empresas) f(metodo string) error {
	if e.fallar == metodo {
		return errBD
	}
	return nil
}

func (e *empresas) Tenants(context.Context) ([]uuid.UUID, error) { return e.orden, e.f("tenants") }

func (e *empresas) EnInstantanea(ctx context.Context, fn func(tx TxInstantanea) error) error {
	tid, _ := tenant.From(ctx)
	tx := &empresaTx{e: e, clientes: e.de[tid]}
	e.abierta = true
	defer func() { e.abierta = false }()
	if err := fn(tx); err != nil {
		return err
	}
	e.eventos = append(e.eventos, tx.nuevos...)
	return nil
}

func (t *empresaTx) Clientes(_ context.Context, ids []uuid.UUID) (out []dominio.Cliente, err error) {
	for _, c := range t.clientes {
		if slices.Contains(ids, c.ID) {
			out = append(out, c)
		}
	}
	return out, t.e.f("clientes")
}

func (t *empresaTx) ClientesDesde(_ context.Context, desde uuid.UUID, limite int) (out []dominio.Cliente, err error) {
	for _, c := range t.clientes {
		if bytes.Compare(c.ID[:], desde[:]) > 0 && len(out) < limite {
			out = append(out, c)
		}
	}
	return out, t.e.f("desde")
}

func (t *empresaTx) Publicar(_ context.Context, evs ...Evento) error {
	t.nuevos = append(t.nuevos, evs...)
	return t.e.f("publicar")
}

// clientesDe: n clientes en orden de id, con un nombre de ese largo.
func clientesDe(n, largo int) []dominio.Cliente {
	out := make([]dominio.Cliente, n)
	for i := range out {
		out[i] = dominio.NuevoCliente(uuid.New(), dominio.DatosCliente{
			Documento: dominio.Documento{Tipo: "1", Numero: "12345678"}, Nombre: strings.Repeat("x", largo),
		})
	}
	slices.SortFunc(out, func(a, b dominio.Cliente) int { return bytes.Compare(a.ID[:], b.ID[:]) })
	return out
}

func TestSnapshot_Paginas(t *testing.T) {
	for nombre, c := range map[string]struct {
		clientes []dominio.Cliente
		paginas  []int
	}{
		"vacío":                  {nil, []int{0}},
		"un lote exacto":         {clientesDe(500, 1), []int{500}},
		"una página exacta":      {clientesDe(1000, 1), []int{1000}},
		"corta por cantidad":     {clientesDe(2001, 1), []int{1000, 1000, 1}},
		"corta antes por tamaño": {clientesDe(3, 300<<10), []int{2, 1}},
	} {
		t.Run(nombre, func(t *testing.T) {
			repo := &empresas{}
			tid := repo.agregar(c.clientes)
			n, err := NuevasReplicas(repo).SolicitarSnapshots(t.Context(), []uuid.UUID{tid, tid}) // repetido: una vez
			if err != nil || n != len(c.paginas) || len(repo.eventos) != n {
				t.Fatalf("%d eventos (%d encolados), %v", n, len(repo.eventos), err)
			}
			var todos []json.RawMessage
			for i, e := range repo.eventos {
				p := e.Data.(paginaSnapshot)
				if e.Tipo != TipoClientesSnapshot || e.Agregado != p.SnapshotID || p.SnapshotID != repo.eventos[0].Agregado ||
					e.Version != p.Pagina || p.Pagina != i+1 || p.TotalPaginas != n || len(p.Clientes) != c.paginas[i] {
					t.Fatalf("evento %d: %s v%d, página %d de %d con %d clientes", i, e.Tipo, e.Version, p.Pagina, p.TotalPaginas, len(p.Clientes))
				}
				if b, err := json.Marshal(p); err != nil || len(b) > maxBytesPagina+1024 {
					t.Fatalf("página %d: %d bytes, %v", p.Pagina, len(b), err)
				}
				todos = append(todos, p.Clientes...)
			}
			if len(todos) != len(c.clientes) {
				t.Fatalf("%d clientes, se esperaban %d", len(todos), len(c.clientes))
			}
			for i, b := range todos {
				var v struct{ ID uuid.UUID }
				if err := json.Unmarshal(b, &v); err != nil || v.ID != c.clientes[i].ID {
					t.Fatalf("cliente %d: %s, %v", i, v.ID, err)
				}
			}
		})
	}
}

func TestSnapshot_Tenants(t *testing.T) {
	repo := &empresas{}
	a, b := repo.agregar(clientesDe(1, 1)), repo.agregar(nil)
	r := NuevasReplicas(repo)
	if n, err := r.SolicitarSnapshots(t.Context(), []uuid.UUID{a, uuid.New()}); !errors.Is(err, dominio.ErrNoEncontrado) || n != 0 || len(repo.eventos) != 0 {
		t.Fatalf("desconocido: %d, %v, %d eventos", n, err, len(repo.eventos))
	}
	if n, err := r.SolicitarSnapshots(t.Context(), nil); err != nil || n != 2 || repo.eventos[0].Agregado == repo.eventos[1].Agregado {
		t.Fatalf("todos: %d, %v", n, err)
	}
	if n, err := r.SolicitarSnapshots(t.Context(), []uuid.UUID{b}); err != nil || n != 1 {
		t.Fatalf("b: %d, %v", n, err)
	}
	r.nuevoID = func() (uuid.UUID, error) { return uuid.Nil, errBD }
	if _, err := r.SolicitarSnapshots(t.Context(), nil); !errors.Is(err, errBD) {
		t.Fatalf("id: %v", err)
	}
}

func TestReplicas_Errores(t *testing.T) {
	for _, metodo := range []string{"tenants", "desde", "publicar"} {
		repo := &empresas{fallar: metodo}
		repo.agregar(clientesDe(1, 1))
		if n, err := NuevasReplicas(repo).SolicitarSnapshots(t.Context(), nil); !errors.Is(err, errBD) || n != 0 || len(repo.eventos) != 0 {
			t.Errorf("%s: %d, %v, %d eventos", metodo, n, err, len(repo.eventos))
		}
	}
	if _, err := NuevasReplicas(&empresas{fallar: "clientes"}).ObtenerClientes(t.Context(), nil); !errors.Is(err, errBD) {
		t.Errorf("obtener: %v", err)
	}
	if err := NuevasReplicas(&empresas{fallar: "desde"}).ListarClientes(t.Context(), nil); !errors.Is(err, errBD) {
		t.Errorf("listar: %v", err)
	}
}

func TestReplicas_Clientes(t *testing.T) {
	repo := &empresas{}
	cs := clientesDe(1000, 1)
	ctx := tenant.With(t.Context(), repo.agregar(cs))
	r := NuevasReplicas(repo)
	var ids []uuid.UUID
	if err := r.ListarClientes(ctx, func(v ClienteVista) error {
		if repo.abierta {
			t.Fatal("se envía con la transacción abierta")
		}
		ids = append(ids, v.ID)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !slices.EqualFunc(ids, cs, func(id uuid.UUID, c dominio.Cliente) bool { return id == c.ID }) {
		t.Fatalf("%d clientes, se esperaban %d en orden", len(ids), len(cs))
	}
	n := 0
	if err := r.ListarClientes(ctx, func(ClienteVista) error { n++; return errBD }); !errors.Is(err, errBD) || n != 1 {
		t.Fatalf("un envío fallido termina la lista: %v tras %d", err, n)
	}
	out, err := r.ObtenerClientes(ctx, []uuid.UUID{cs[3].ID, uuid.New()})
	if err != nil || len(out) != 1 || out[0].ID != cs[3].ID {
		t.Fatalf("obtener: %v %v", out, err)
	}
}
