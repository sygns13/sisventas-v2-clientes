// Federación (05-clientes T7, design §3.3): router Cosmo real en
// Testcontainers, subgrafo real de Clientes y un subgrafo falso de 09-ventas
// que extiende Cliente.
package integracion_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"

	"github.com/sygns13/sisventas-v2-libs-go/testkit"
)

const (
	imagenRouter  = "ghcr.io/wundergraph/cosmo/router:0.386.0" // la de 13-graphql-lectura
	dirFederacion = "testdata/federacion/"
)

var sellar = flag.Bool("sellar", false, "reescribe el sello del supergrafo (lo usa `task gql:componer`)")

// El supergrafo versionado corresponde a sus fuentes: si cambia un SDL sin
// `task gql:componer`, falla. No requiere Docker ni Node.
func TestSupergrafoAlDia(t *testing.T) {
	var b strings.Builder
	for _, f := range []string{"../../contratos/graphql/clientes.graphql", dirFederacion + "ventas.graphql", dirFederacion + "compose.yaml", dirFederacion + "supergrafo.json"} {
		fmt.Fprintf(&b, "%x  %s\n", sha256.Sum256(bytes.ReplaceAll(leerArchivo(t, f), []byte("\r\n"), []byte("\n"))), f)
	}
	const sello = dirFederacion + "supergrafo.sha256"
	if *sellar {
		if err := os.WriteFile(sello, []byte(b.String()), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	if string(bytes.ReplaceAll(leerArchivo(t, sello), []byte("\r\n"), []byte("\n"))) != b.String() {
		t.Fatal("el supergrafo no corresponde a sus fuentes: corra `task gql:componer`")
	}
}

func leerArchivo(t testing.TB, ruta string) []byte {
	t.Helper()
	b, err := os.ReadFile(ruta)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// subgrafoFalso responde _entities con un ejecutor mínimo: entidad da el
// objeto de cada representación; un valor func(args) es un campo con
// argumentos.
type subgrafoFalso struct {
	peticiones atomic.Int64
	sinToken   atomic.Int64
	entidad    func(tipo, id string) obj
}

type conArgs func(args map[string]any) any

func (s *subgrafoFalso) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.peticiones.Add(1)
	if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
		s.sinToken.Add(1)
	}
	var p struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	doc, err := parser.ParseQuery(&ast.Source{Input: p.Query})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	raiz := obj{"_entities": conArgs(func(args map[string]any) any {
		var out []any
		for _, rep := range args["representations"].([]any) {
			m := rep.(map[string]any)
			e := s.entidad(m["__typename"].(string), m["id"].(string))
			e["__typename"], e["id"] = m["__typename"], m["id"]
			out = append(out, e)
		}
		return out
	})}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(obj{"data": proyectar(raiz, doc.Operations[0].SelectionSet, doc, p.Variables)})
}

func proyectar(v any, sel ast.SelectionSet, doc *ast.QueryDocument, vars map[string]any) any {
	switch v := v.(type) {
	case []any:
		out := make([]any, len(v))
		for i := range v {
			out[i] = proyectar(v[i], sel, doc, vars)
		}
		return out
	case obj:
		if v == nil {
			return nil
		}
		out := obj{}
		for _, s := range sel {
			switch s := s.(type) {
			case *ast.Field:
				hijo := v[s.Name]
				if f, ok := hijo.(conArgs); ok {
					args := map[string]any{}
					for _, a := range s.Arguments {
						args[a.Name], _ = a.Value.Value(vars)
					}
					hijo = f(args)
				}
				out[s.Alias] = proyectar(hijo, s.SelectionSet, doc, vars)
			case *ast.InlineFragment:
				if s.TypeCondition == "" || s.TypeCondition == v["__typename"] {
					maps.Copy(out, proyectar(v, s.SelectionSet, doc, vars).(obj))
				}
			case *ast.FragmentSpread:
				maps.Copy(out, proyectar(v, doc.Fragments.ForName(s.Name).SelectionSet, doc, vars).(obj))
			}
		}
		return out
	}
	return v
}

// router levanta Cosmo en modo archivo con el supergrafo versionado y cada
// subgrafo en su servidor de prueba. Devuelve la URL de /graphql.
func router(t *testing.T, subgrafos map[string]http.Handler) string {
	t.Helper()
	var puertos []int
	cfg := `version: "1"
listen_addr: 0.0.0.0:3002
execution_config: { file: { path: /grafo/supergrafo.json } }
graphql_metrics: { enabled: false }
telemetry: { tracing: { enabled: false }, metrics: { otlp: { enabled: false }, prometheus: { enabled: false } } }
headers: { all: { request: [{ op: propagate, named: Authorization }] } }
traffic_shaping: { all: { request_timeout: 10s, retry: { enabled: false } } }
override_routing_url:
  subgraphs:
`
	for _, nombre := range slices.Sorted(maps.Keys(subgrafos)) {
		srv := httptest.NewServer(subgrafos[nombre])
		t.Cleanup(srv.Close)
		u, err := url.Parse(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		p, err := strconv.Atoi(u.Port())
		if err != nil {
			t.Fatal(err)
		}
		puertos = append(puertos, p)
		cfg += fmt.Sprintf("    %s: http://%s:%d/graphql\n", nombre, testcontainers.HostInternal, p)
	}
	c, err := testcontainers.GenericContainer(t.Context(), testcontainers.GenericContainerRequest{
		Started: true,
		ContainerRequest: testcontainers.ContainerRequest{
			Image: imagenRouter, ExposedPorts: []string{"3002/tcp"}, HostAccessPorts: puertos,
			Env: map[string]string{"CONFIG_PATH": "/grafo/config.yaml"},
			Files: []testcontainers.ContainerFile{
				{Reader: strings.NewReader(cfg), ContainerFilePath: "/grafo/config.yaml", FileMode: 0o644},
				{Reader: bytes.NewReader(leerArchivo(t, dirFederacion+"supergrafo.json")), ContainerFilePath: "/grafo/supergrafo.json", FileMode: 0o644},
			},
			WaitingFor: wait.ForHTTP("/health/ready").WithPort("3002/tcp").WithStartupTimeout(time.Minute),
		},
	})
	testcontainers.CleanupContainer(t, c)
	if err != nil {
		if c != nil {
			if l, e := c.Logs(t.Context()); e == nil {
				b, _ := io.ReadAll(l)
				t.Logf("%s", b)
			}
		}
		t.Fatal(err)
	}
	dir, err := c.PortEndpoint(t.Context(), "3002/tcp", "http")
	if err != nil {
		t.Fatal(err)
	}
	return dir + "/graphql"
}

// Una consulta al router: el listado sale de Clientes y los comprobantes de
// Ventas, con una petición a cada subgrafo (sin N+1) y el token propagado.
func TestFederacion_ClienteExtendidoPorVentas(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	id1 := a.crearOK(t, tA, doc("6", rucA, obj{"nombre": "Andes Uno"}))
	id2 := a.crearOK(t, tA, doc("1", "12345678", obj{"nombre": "Andes Dos"}))
	ventas := &subgrafoFalso{entidad: func(tipo, id string) obj {
		return obj{
			"ultimaCompra": map[string]any{id1: "2026-12-20"}[id],
			"ultimosComprobantes": conArgs(func(args map[string]any) any {
				if tipo != "Cliente" || id != id1 {
					return []any{}
				}
				return []any{obj{"id": "c1", "numero": fmt.Sprint("F001-", args["limite"])}}
			}),
		}
	}}
	var aClientes atomic.Int64
	clientes := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			aClientes.Add(1)
		}
		a.h.ServeHTTP(w, r)
	})
	dir := router(t, map[string]http.Handler{"clientes": clientes, "ventas": ventas})
	aClientes.Store(0)
	ventas.peticiones.Store(0)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, dir, strings.NewReader(js(obj{
		"query":     `query($q: String) { clientes(buscar: $q) { total items { id nombre tipoDocumento { abreviatura } credito { motivoBloqueo } ultimaCompra ultimosComprobantes(limite: 3) { numero } } } }`,
		"variables": obj{"q": "andes"}})))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+a.token(tA, "vendedor"))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	cuerpo, _ := io.ReadAll(res.Body)
	var r gqlResp
	if err := json.Unmarshal(cuerpo, &r); err != nil || res.StatusCode != http.StatusOK || len(r.Errors) > 0 {
		t.Fatalf("HTTP %d %v: %s", res.StatusCode, err, cuerpo)
	}
	want := js(obj{"clientes": obj{"total": 2, "items": []obj{
		{"id": id2, "nombre": "Andes Dos", "tipoDocumento": obj{"abreviatura": "DNI"}, "credito": obj{"motivoBloqueo": "SIN_LINEA"}, "ultimaCompra": nil, "ultimosComprobantes": []any{}},
		{"id": id1, "nombre": "Andes Uno", "tipoDocumento": obj{"abreviatura": "RUC"}, "credito": obj{"motivoBloqueo": "SIN_LINEA"}, "ultimaCompra": "2026-12-20", "ultimosComprobantes": []obj{{"numero": "F001-3"}}},
	}}})
	if js(r.Data) != want {
		t.Errorf("%s\nse esperaba\n%s", js(r.Data), want)
	}
	if c, v := aClientes.Load(), ventas.peticiones.Load(); c != 1 || v != 1 || ventas.sinToken.Load() != 0 {
		t.Errorf("%d peticiones a clientes y %d a ventas (%d sin token); se esperaba 1 y 1", c, v, ventas.sinToken.Load())
	}
}
