package graphqlapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
	authkit "github.com/sygns13/sisventas-v2-libs-go/auth/testkit"

	graphqlapi "github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/graphql"
	httpapi "github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/http"
	"github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
	"github.com/sygns13/sisventas-v2-clientes/internal/permisos"
)

var tenantA = uuid.MustParse("0193a1c0-0000-7000-8000-00000000000a")

// memoria implementa aplicacion.Lecturas y cuenta las llamadas. La búsqueda y
// el aislamiento se prueban con PostgreSQL (test/integracion).
type memoria struct {
	mu       sync.Mutex
	llamadas map[string]int
	falla    error
	panico   bool
	clientes []dominio.Cliente
	filtro   aplicacion.Filtro
}

func (m *memoria) llamar(metodo string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.llamadas[metodo]++
	if m.panico {
		panic("dato secreto")
	}
	return m.falla
}

func (m *memoria) uno(metodo string, si func(dominio.Cliente) bool) (dominio.Cliente, error) {
	if err := m.llamar(metodo); err != nil {
		return dominio.Cliente{}, err
	}
	if i := slices.IndexFunc(m.clientes, si); i >= 0 {
		return m.clientes[i], nil
	}
	return dominio.Cliente{}, dominio.ErrNoEncontrado
}

func (m *memoria) BuscarClientes(_ context.Context, f aplicacion.Filtro) ([]dominio.Cliente, int, error) {
	m.filtro = f
	return m.clientes[:min(f.Limite, len(m.clientes))], len(m.clientes), m.llamar("BuscarClientes")
}

func (m *memoria) ClientesPorID(_ context.Context, ids []uuid.UUID) (out []dominio.Cliente, err error) {
	for _, c := range m.clientes {
		if slices.Contains(ids, c.ID) {
			out = append(out, c)
		}
	}
	return out, m.llamar("ClientesPorID")
}

func (m *memoria) ClientePorDocumento(_ context.Context, d dominio.Documento) (dominio.Cliente, error) {
	return m.uno("ClientePorDocumento", func(c dominio.Cliente) bool { return c.Documento == d })
}

func (m *memoria) ClientesVarios(context.Context) (dominio.Cliente, error) {
	return m.uno("ClientesVarios", func(c dominio.Cliente) bool { return c.EsVarios })
}

func (m *memoria) TiposDocumento(context.Context) ([]aplicacion.TipoDocumento, error) {
	return []aplicacion.TipoDocumento{
		{Codigo: "0", Abreviatura: "OTROS", Descripcion: "Otros"},
		{Codigo: "1", Abreviatura: "DNI", Descripcion: "Documento Nacional de Identidad", LongitudMin: new(8), LongitudMax: new(8), SoloDigitos: true},
		{Codigo: "6", Abreviatura: "RUC", Descripcion: "Registro Único de Contribuyentes", LongitudMin: new(11), LongitudMax: new(11), SoloDigitos: true},
	}, m.llamar("TiposDocumento")
}

type sub struct {
	t   *testing.T
	idp *authkit.IdP
	mem *memoria
	h   http.Handler
}

// nuevo: "Clientes varios", 19 clientes con DNI y uno con RUC, NO_HABIDO y con
// crédito.
func nuevo(t *testing.T) *sub {
	t.Helper()
	m := &memoria{llamadas: map[string]int{}, clientes: []dominio.Cliente{dominio.NuevoClientesVarios(uuid.New())}}
	for i := range 19 {
		m.clientes = append(m.clientes, dominio.NuevoCliente(uuid.New(), dominio.DatosCliente{
			Documento: dominio.Documento{Tipo: "1", Numero: fmt.Sprint(70000000 + i)}, Nombre: fmt.Sprintf("Cliente %02d", i),
		}))
	}
	r := dominio.NuevoCliente(uuid.New(), dominio.DatosCliente{
		Documento: dominio.Documento{Tipo: "6", Numero: "20131312955"}, Nombre: "Los Andes S.A.C.", NombreComercial: new("Los Andes"),
		Ubigeo: new("150101"), Correos: []string{"a@andes.example", "b@andes.example"},
	})
	r.Condicion = dominio.DatosCondicion{Condicion: dominio.NoHabido, Estado: new("BAJA"), ConsultadaEn: new(time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC))}
	r.Credito = dominio.Credito{Linea: 150000, Usado: 32050}
	r.Version = 4
	m.clientes = append(m.clientes, r)
	idp := authkit.NuevoIdP(t)
	cfg := idp.Config()
	cfg.Politica = permisos.Politica()
	v, err := auth.NewVerifier(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	return &sub{t: t, idp: idp, mem: m, h: auth.HTTPMiddleware(v)(httpapi.RequiereEmpresa(graphqlapi.Handler(aplicacion.NuevasConsultas(m))))}
}

type respuesta struct {
	Data   map[string]any `json:"data"`
	Errors []struct {
		Message    string         `json:"message"`
		Extensions map[string]any `json:"extensions"`
	} `json:"errors"`
}

func (s *sub) http(token, consulta string, vars map[string]any) *httptest.ResponseRecorder {
	s.t.Helper()
	b, _ := json.Marshal(map[string]any{"query": consulta, "variables": vars})
	req := httptest.NewRequestWithContext(s.t.Context(), http.MethodPost, "/graphql", strings.NewReader(string(b)))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, req)
	return rec
}

func (s *sub) consultar(rol, consulta string, vars map[string]any) respuesta {
	s.t.Helper()
	rec := s.http(s.idp.Firmar(s.idp.Usuario(tenantA, rol)), consulta, vars)
	var r respuesta
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
		s.t.Fatalf("HTTP %d: %v: %s", rec.Code, err, rec.Body)
	}
	return r
}

// leer consulta como vendedor y exige que no haya errores.
func (s *sub) leer(consulta string, vars map[string]any) map[string]any {
	s.t.Helper()
	r := s.consultar("vendedor", consulta, vars)
	if len(r.Errors) > 0 {
		s.t.Fatalf("errores: %+v", r.Errors)
	}
	return r.Data
}

func (s *sub) exigirLlamadas(want map[string]int) {
	s.t.Helper()
	s.mem.mu.Lock()
	defer s.mem.mu.Unlock()
	if fmt.Sprint(s.mem.llamadas) != fmt.Sprint(want) {
		s.t.Errorf("llamadas %v, se esperaban %v", s.mem.llamadas, want)
	}
	s.mem.llamadas = map[string]int{}
}

func ruta(m any, claves ...any) any {
	for _, k := range claves {
		switch c := k.(type) {
		case string:
			m = m.(map[string]any)[c]
		case int:
			m = m.([]any)[c]
		}
	}
	return m
}

func (r respuesta) codigo() any {
	if len(r.Errors) == 0 {
		return nil
	}
	return r.Errors[0].Extensions["code"]
}

// Todas las consultas del SDL, para los permisos.
var consultasRaiz = []string{
	`{ clientes { total } }`, `{ cliente(id: "x") { id } }`, `{ clientePorDocumento(tipoDocumento: "1", numero: "1") { id } }`,
	`{ clientesVarios { id } }`, `{ _entities(representations: [{__typename: "Cliente", id: "x"}]) { __typename } }`,
}

// Permiso por resolver: sin clientes:leer ninguna consulta llega a la BD, y
// todos los roles de empresa lo tienen (R376).
func TestPermisos_PorResolver(t *testing.T) {
	s := nuevo(t)
	for _, q := range consultasRaiz {
		r := s.consultar("rol-desconocido", q, nil)
		if r.codigo() != graphqlapi.CodigoProhibido || r.Errors[0].Message != "No tiene permiso para esta operación." {
			t.Errorf("%s sin permiso: %+v", q, r)
		}
	}
	s.exigirLlamadas(map[string]int{})
	for _, rol := range []string{"empresa-owner", "empresa-admin", "vendedor", "cajero", "almacenero", "reportes-lectura"} {
		for _, q := range consultasRaiz {
			if r := s.consultar(rol, q, nil); len(r.Errors) > 0 {
				t.Errorf("%s, %s: %+v", rol, q, r.Errors)
			}
		}
	}
	// Una consulta nueva del SDL debe agregarse a consultasRaiz. _service no expone datos.
	for _, f := range ruta(s.leer(`{ __schema { queryType { fields { name } } } }`, nil), "__schema", "queryType", "fields").([]any) {
		nombre := ruta(f, "name").(string)
		if nombre != "_service" && !slices.ContainsFunc(consultasRaiz, func(q string) bool {
			return strings.HasPrefix(q, "{ "+nombre+" ") || strings.HasPrefix(q, "{ "+nombre+"(")
		}) {
			t.Errorf("falta probar el permiso de %s", nombre)
		}
	}
}

func TestAutenticacionHTTP(t *testing.T) {
	s := nuevo(t)
	for nombre, c := range map[string]struct {
		token string
		want  int
	}{
		"sin token": {"", 401}, "platform-admin": {s.idp.Firmar(s.idp.Plataforma()), 403}, "servicio": {s.idp.Firmar(s.idp.Servicio("svc-ventas")), 403},
	} {
		if rec := s.http(c.token, consultasRaiz[0], nil); rec.Code != c.want {
			t.Errorf("%s: %d", nombre, rec.Code)
		}
	}
}

const camposCliente = `id tipoDocumento { codigo abreviatura descripcion longitudMin longitudMax soloDigitos } numeroDocumento nombre nombreComercial
  direccion ubigeo correos telefono esClientesVarios condicionSunat estadoContribuyente condicionConsultadaEn
  credito { linea usado disponible bloqueado bloqueoManual motivoBloqueo } activo version`

func TestClientes_CamposYSinNMasUno(t *testing.T) {
	s := nuevo(t)
	d := s.leer(`{ clientes(tamano: 100) { total pagina tamano items { `+camposCliente+` } } }`, nil)
	items := ruta(d, "clientes", "items").([]any)
	if len(items) != 21 || ruta(d, "clientes", "total") != 21.0 || ruta(d, "clientes", "tamano") != 100.0 {
		t.Fatalf("%v", d)
	}
	got, _ := json.Marshal(items[20])
	want, _ := json.Marshal(map[string]any{
		"id": s.mem.clientes[20].ID, "numeroDocumento": "20131312955", "nombre": "Los Andes S.A.C.", "nombreComercial": "Los Andes",
		"tipoDocumento": map[string]any{"codigo": "6", "abreviatura": "RUC", "descripcion": "Registro Único de Contribuyentes", "longitudMin": 11, "longitudMax": 11, "soloDigitos": true},
		"direccion":     nil, "ubigeo": "150101", "correos": []string{"a@andes.example", "b@andes.example"}, "telefono": nil, "esClientesVarios": false,
		"condicionSunat": "NO_HABIDO", "estadoContribuyente": "BAJA", "condicionConsultadaEn": "2026-12-01T08:00:00Z",
		"credito": map[string]any{"linea": "1500.00", "usado": "320.50", "disponible": "0", "bloqueado": true, "bloqueoManual": false, "motivoBloqueo": "NO_HABIDO"},
		"activo":  true, "version": 4,
	})
	if string(got) != string(want) {
		t.Errorf("%s\nse esperaba\n%s", got, want)
	}
	if v := items[0]; ruta(v, "esClientesVarios") != true || ruta(v, "numeroDocumento") != "-" || ruta(v, "tipoDocumento", "longitudMin") != nil ||
		ruta(v, "condicionConsultadaEn") != nil || len(ruta(v, "correos").([]any)) != 0 {
		t.Errorf("clientes varios: %v", v)
	}
	s.exigirLlamadas(map[string]int{"BuscarClientes": 1, "TiposDocumento": 1})
	// El catálogo solo se lee si la consulta lo pide.
	s.leer(`{ clientes { items { nombre } } }`, nil)
	s.exigirLlamadas(map[string]int{"BuscarClientes": 1})
}

func TestClientes_Filtro(t *testing.T) {
	s := nuevo(t)
	for _, c := range []struct {
		args, want string
	}{
		{``, `texto "" palabras [] activo true limite 20 desde 0`},
		{`(activo: null, pagina: 2, tamano: 5)`, `texto "" palabras [] activo todos limite 5 desde 10`},
		{`(buscar: "  los  andes los ", activo: false)`, `texto "los andes los" palabras [andes los] activo false limite 20 desde 0`},
	} {
		s.leer(`{ clientes`+c.args+` { total } }`, nil)
		f := s.mem.filtro
		activo := "todos"
		if f.Activo != nil {
			activo = fmt.Sprint(*f.Activo)
		}
		if got := fmt.Sprintf("texto %q palabras %v activo %s limite %d desde %d", f.Texto, f.Palabras, activo, f.Limite, f.Desde); got != c.want {
			t.Errorf("%s: %s, se esperaba %s", c.args, got, c.want)
		}
	}
}

func TestClienteUno(t *testing.T) {
	s := nuevo(t)
	d := s.leer(`query($id: ID!) { cliente(id: $id) { nombre } otro: cliente(id: "no-es-uuid") { id } falta: cliente(id: "`+uuid.NewString()+`") { id }
	  doc: clientePorDocumento(tipoDocumento: "6", numero: " 2013 1312955") { nombre } tipo: clientePorDocumento(tipoDocumento: "1", numero: "20131312955") { id }
	  nulo: clientePorDocumento(tipoDocumento: "1", numero: "1\u0000") { id } clientesVarios { nombre } }`, map[string]any{"id": s.mem.clientes[3].ID})
	if ruta(d, "cliente", "nombre") != "Cliente 02" || d["otro"] != nil || d["falta"] != nil || ruta(d, "doc", "nombre") != "Los Andes S.A.C." ||
		d["tipo"] != nil || d["nulo"] != nil || ruta(d, "clientesVarios", "nombre") != "Clientes varios" {
		t.Fatalf("%v", d)
	}
	// Antes de que llegue EmpresaRegistrada: NOT_FOUND, no un error interno.
	s.mem.clientes = s.mem.clientes[1:]
	if r := s.consultar("cajero", `{ clientesVarios { id } }`, nil); r.codigo() != graphqlapi.CodigoNoEncontrado {
		t.Fatalf("%+v", r)
	}
}

func TestEntidades_PorLotes(t *testing.T) {
	s := nuevo(t)
	var reps []any
	for _, c := range s.mem.clientes {
		reps = append(reps, map[string]any{"__typename": "Cliente", "id": c.ID})
	}
	reps = append(reps, map[string]any{"__typename": "Cliente", "id": uuid.New()}, map[string]any{"__typename": "Cliente", "id": "x"}, reps[1])
	ents := s.leer(`query($r: [_Any!]!) { _entities(representations: $r) { ... on Cliente { nombre tipoDocumento { abreviatura } } } }`,
		map[string]any{"r": reps})["_entities"].([]any)
	if len(ents) != 24 || ruta(ents, 1, "nombre") != "Cliente 00" || ruta(ents, 20, "tipoDocumento", "abreviatura") != "RUC" ||
		ents[21] != nil || ents[22] != nil || ruta(ents, 23, "nombre") != "Cliente 00" {
		t.Fatalf("entidades: %v", ents)
	}
	s.exigirLlamadas(map[string]int{"ClientesPorID": 1, "TiposDocumento": 1})
}

// R165: mensajes enmascarados, extensions solo con code.
func TestErrores(t *testing.T) {
	s := nuevo(t)
	for q, want := range map[string]string{
		`{ clientes(tamano: 101, pagina: -1) { total } }`:                    "pagina: Debe ser 0 o mayor.; tamano: Debe estar entre 1 y 100.",
		`{ clientes(tamano: 0) { total } }`:                                  "tamano: Debe estar entre 1 y 100.",
		`{ clientes(buscar: "a\u0000b") { total } }`:                         "buscar: Tiene caracteres no permitidos.",
		`{ clientes(buscar: "` + strings.Repeat("ñ", 501) + `") { total } }`: "buscar: Máximo 500 caracteres.",
	} {
		if r := s.consultar("cajero", q, nil); r.codigo() != graphqlapi.CodigoEntrada || r.Errors[0].Message != want {
			t.Errorf("%.60s: %+v", q, r)
		}
	}
	s.exigirLlamadas(map[string]int{})
	if r := s.consultar("cajero", `{ noExiste }`, nil); r.codigo() != "GRAPHQL_VALIDATION_FAILED" {
		t.Fatalf("consulta inválida: %+v", r)
	}
	interno := func(q string) {
		t.Helper()
		r := s.consultar("cajero", q, nil)
		if len(r.Errors) != 1 || r.Errors[0].Message != "Error interno." || r.codigo() != graphqlapi.CodigoInterno || len(r.Errors[0].Extensions) != 1 {
			t.Errorf("%s: error sin enmascarar: %+v", q, r)
		}
	}
	id := s.mem.clientes[1].ID.String()
	todas := []string{`{ clientes { total } }`, `{ cliente(id: "` + id + `") { id } }`, `{ clientePorDocumento(tipoDocumento: "1", numero: "1") { id } }`, `{ clientesVarios { id } }`}
	s.mem.falla = errors.New(`pq: relation "clientes" SELECT secreto`)
	for _, q := range todas {
		interno(q)
	}
	s.mem.falla, s.mem.panico = nil, true
	for _, q := range todas {
		interno(q)
	}
	// Un tipo fuera del catálogo (lo impide la FK) es un error interno, no un pánico.
	s.mem.panico = false
	s.mem.clientes[1].Documento.Tipo = "Z"
	interno(`{ cliente(id: "` + id + `") { tipoDocumento { codigo } } }`)
}

// El subgrafo publica el SDL del contrato (_service, composición).
func TestService_SDL(t *testing.T) {
	s := nuevo(t)
	sdl, _ := ruta(s.leer(`{ _service { sdl } }`, nil), "_service", "sdl").(string)
	for _, linea := range []string{`type Cliente @key(fields: "id")`, `type TipoDocumentoIdentidad @shareable`, "clientePorDocumento(tipoDocumento: ID!, numero: String!): Cliente"} {
		if !strings.Contains(sdl, linea) {
			t.Errorf("SDL sin %q", linea)
		}
	}
}
