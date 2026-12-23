// Integración del subgrafo GraphQL (05-clientes T7, H-CLI-05): HTTP real →
// resolvers → PostgreSQL (RLS) con dos tenants; búsqueda y su orden, p95 con
// 50 000 clientes por tenant (CLI-NF1), kit de seguridad y logs sin datos
// personales.
package integracion_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	authkit "github.com/sygns13/sisventas-v2-libs-go/auth/testkit"
	"github.com/sygns13/sisventas-v2-libs-go/obs"
	"github.com/sygns13/sisventas-v2-libs-go/testkit"

	graphqlapi "github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/graphql"
	pb "github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/grpc/pb/sv/clientes/v1"
	httpapi "github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/http"
	"github.com/sygns13/sisventas-v2-clientes/test/sintetico"
)

type gqlResp struct {
	Data   obj `json:"data"`
	Errors []struct {
		Message    string `json:"message"`
		Extensions obj    `json:"extensions"`
	} `json:"errors"`
}

func (a *api) post(t testing.TB, token, consulta string, vars obj) (int, gqlResp) {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, httpapi.RutaGraphQL, strings.NewReader(js(obj{"query": consulta, "variables": vars})))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	var r gqlResp
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
			t.Fatalf("%v: %s", err, rec.Body)
		}
	}
	return rec.Code, r
}

// gql exige 200 sin errores y devuelve data.
func (a *api) gql(t testing.TB, token, consulta string, vars obj) obj {
	t.Helper()
	estado, r := a.post(t, token, consulta, vars)
	if estado != http.StatusOK || len(r.Errors) > 0 {
		t.Fatalf("HTTP %d: %+v", estado, r)
	}
	return r.Data
}

func campo(v any, claves ...any) any {
	for _, k := range claves {
		switch k := k.(type) {
		case string:
			m, _ := v.(obj)
			v = m[k]
		case int:
			l, ok := v.([]any)
			if !ok || k >= len(l) {
				return nil
			}
			v = l[k]
		}
	}
	return v
}

// cargarSintetico siembra n clientes en cada tenant y actualiza las
// estadísticas, como hace autovacuum en un servicio en marcha.
func (a *api) cargarSintetico(t *testing.T, n int, tenants ...uuid.UUID) {
	t.Helper()
	for _, tid := range tenants {
		if err := a.enTenant(t.Context(), tid, func(tx pgx.Tx) error { return sintetico.Cargar(t.Context(), tx, tid, n) }); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := testkit.Pool(t, a.bd.Owner).Exec(t.Context(), "ANALYZE"); err != nil {
		t.Fatal(err)
	}
}

const variosSQL = `INSERT INTO clientes (id, tenant_id, tipo_documento, numero_documento, nombre, condicion_sunat, es_clientes_varios) VALUES (gen_random_uuid(), '{T}', '0', '-', 'Clientes varios', 'NO_APLICA', true)`

func TestGraphQL_Busqueda(t *testing.T) {
	a := nuevaAPI(t)
	tA, tB := testkit.TenantA, testkit.TenantB
	alta := func(tid uuid.UUID, tipo, numero, nombre string) string {
		return a.crearOK(t, tid, doc(tipo, numero, obj{"nombre": nombre, "nombreComercial": "Oculto"}))
	}
	alta(tA, "1", "70000071", "Peña Ñahui, José")
	alta(tA, "1", "70000072", "José Peña")
	alta(tA, "6", rucA, "Comercial Peña S.A.C.")
	alta(tA, "0", "70000071-A", "Zeta 100% real")
	alta(tA, "0", "X-70000071", "Beta_uno")
	alta(tA, "0", "JOSE-1", "Un pasaporte")
	alta(tB, "1", "70000071", "José de otra empresa")
	a.accion(t, tA, alta(tA, "1", "70000079", "José Inactivo"), "desactivar").estado(204)
	a.sembrarSQL(t, tA, variosSQL)

	numeros := func(tid uuid.UUID, vars obj) string {
		t.Helper()
		d := campo(a.gql(t, a.token(tid, "vendedor"), `query($q: String, $act: Boolean = true, $p: Int, $n: Int) {
		  clientes(buscar: $q, activo: $act, pagina: $p, tamano: $n) { total items { numeroDocumento } } }`, vars), "clientes")
		out := []string{fmt.Sprint(campo(d, "total"))}
		for _, i := range campo(d, "items").([]any) {
			out = append(out, campo(i, "numeroDocumento").(string))
		}
		return strings.Join(out, " ")
	}
	for _, c := range []struct {
		vars obj
		want string
	}{
		{obj{"q": "70000071"}, "3 70000071 70000071-A X-70000071"}, // exacto, empieza, contiene
		{obj{"q": "7000007"}, "4 70000072 70000071 70000071-A X-70000071"},
		{obj{"q": "jose"}, "3 JOSE-1 70000072 70000071"}, // número que empieza, nombre que empieza, resto
		{obj{"q": "PENA jo"}, "2 70000072 70000071"},     // todas las palabras, sin tildes ni orden
		{obj{"q": "peña comercial"}, "1 " + rucA},
		{obj{"q": "100%"}, "1 70000071-A"}, // comodines literales
		{obj{"q": "a_u"}, "1 X-70000071"},
		{obj{"q": "varios"}, "1 -"},
		{obj{"q": "oculto"}, "0"}, // el nombre comercial no se busca
		{obj{"q": "zzz"}, "0"},
		{obj{"q": "jose", "act": nil}, "4 JOSE-1 70000079 70000072 70000071"},
		{obj{"q": "jose", "act": false}, "1 70000079"},
		{obj{}, "7 X-70000071 - " + rucA + " 70000072 70000071 JOSE-1 70000071-A"}, // por nombre
	} {
		if got := numeros(tA, c.vars); got != c.want {
			t.Errorf("%v: %q, se esperaba %q", c.vars, got, c.want)
		}
	}
	if got := numeros(tB, obj{"q": "jose"}); got != "1 70000071" {
		t.Errorf("empresa B: %q", got)
	}
	// Contraparte v2 del escenario 7 de T1 (clientes-listado-busqueda, L5): páginas desde 0 y total.
	for p, want := range []string{"3 70000071 70000071-A", "3 X-70000071", "3"} {
		if got := numeros(tA, obj{"q": "70000071", "p": p, "n": 2}); got != want {
			t.Errorf("página %d: %q, se esperaba %q", p, got, want)
		}
	}
}

// La misma vista que REST, por los tres caminos de lectura.
func TestGraphQL_Cliente(t *testing.T) {
	a := nuevaAPI(t)
	tA, tB := testkit.TenantA, testkit.TenantB
	id := a.crearOK(t, tA, doc("6", rucA, obj{"correos": []string{"a@b.example"}, "ubigeo": "150101"}))
	a.sembrarSQL(t, tA, `UPDATE clientes SET linea_credito = 1500, credito_usado = 320.5, condicion_sunat = 'HABIDO', condicion_consultada_en = '2026-12-01T08:00:00Z' WHERE id = $1`, id)
	const campos = `{ id tipoDocumento { codigo abreviatura longitudMax } numeroDocumento ubigeo correos condicionSunat condicionConsultadaEn credito { linea usado disponible bloqueado motivoBloqueo } version }`
	want := js(obj{
		"id": id, "tipoDocumento": obj{"codigo": "6", "abreviatura": "RUC", "longitudMax": 11}, "numeroDocumento": rucA, "ubigeo": "150101",
		"correos": []string{"a@b.example"}, "condicionSunat": "HABIDO", "condicionConsultadaEn": "2026-12-01T08:00:00Z",
		"credito": obj{"linea": "1500.00", "usado": "320.50", "disponible": "1179.50", "bloqueado": false, "motivoBloqueo": nil}, "version": 1,
	})
	consulta := `query($id: ID!, $n: String!) { cliente(id: $id) ` + campos + ` clientePorDocumento(tipoDocumento: "6", numero: $n) ` + campos +
		` _entities(representations: [{__typename: "Cliente", id: "` + id + `"}]) { ... on Cliente ` + campos + ` } }`
	d := a.gql(t, a.token(tA, "almacenero"), consulta, obj{"id": id, "n": " 2013 1312955"})
	for nombre, v := range map[string]any{"cliente": d["cliente"], "clientePorDocumento": d["clientePorDocumento"], "_entities": campo(d, "_entities", 0)} {
		if js(v) != want {
			t.Errorf("%s: %s\nse esperaba %s", nombre, js(v), want)
		}
	}
	if d := a.gql(t, a.token(tB, "vendedor"), consulta, obj{"id": id, "n": rucA}); d["cliente"] != nil || d["clientePorDocumento"] != nil || campo(d, "_entities", 0) != nil {
		t.Errorf("la empresa B ve %v", d)
	}
	// Clientes varios: NOT_FOUND hasta que se crea.
	if _, r := a.post(t, a.token(tA, "cajero"), `{ clientesVarios { id } }`, nil); len(r.Errors) != 1 || r.Errors[0].Extensions["code"] != graphqlapi.CodigoNoEncontrado {
		t.Errorf("%+v", r)
	}
	a.sembrarSQL(t, tA, variosSQL)
	if v := a.gql(t, a.token(tA, "cajero"), `{ clientesVarios { numeroDocumento esClientesVarios tipoDocumento { codigo } credito { motivoBloqueo } } }`, nil)["clientesVarios"]; js(v) != `{"credito":{"motivoBloqueo":"SIN_LINEA"},"esClientesVarios":true,"numeroDocumento":"-","tipoDocumento":{"codigo":"0"}}` {
		t.Errorf("%s", js(v))
	}
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// CLI-NF1 con 50 000 clientes en cada uno de dos tenants: por número exacto
// p95 < 30 ms; por nombre p95 < 100 ms. Secuencial (levantarAPI): mide tiempo.
func TestGraphQL_P95(t *testing.T) {
	const clientes, n = 50_000, 100
	a := levantarAPI(t)
	tA, tB := testkit.TenantA, testkit.TenantB
	a.cargarSintetico(t, clientes, tA, tB)
	token := a.token(tA, "vendedor")
	const items = `{ id nombre numeroDocumento condicionSunat tipoDocumento { abreviatura } credito { disponible motivoBloqueo } }`
	texto := `query($q: String) { clientes(buscar: $q) { total items ` + items + ` } }`
	exacto := `query($t: ID!, $q: String!) { clientePorDocumento(tipoDocumento: $t, numero: $q) ` + items + ` }`
	ape := func(i int) string { return sintetico.Apellidos[i%len(sintetico.Apellidos)] }
	hay := func(d obj) bool { return campo(d, "clientes", "total") != 0.0 }
	da := func(obj) bool { return true }
	for _, c := range []struct {
		nombre, consulta string
		umbral           time.Duration
		vars             func(i int) obj
		ok               func(d obj) bool
	}{
		{"número exacto", exacto, 30 * time.Millisecond, func(i int) obj {
			tipo, num := sintetico.Documento(i*397%clientes + 1)
			return obj{"t": tipo, "q": num}
		}, func(d obj) bool { return d["clientePorDocumento"] != nil }},
		{"nombre: una palabra", texto, 100 * time.Millisecond, func(i int) obj { return obj{"q": ape(i)} }, hay},
		{"nombre: dos palabras, sin tildes", texto, 100 * time.Millisecond, func(i int) obj { return obj{"q": "mari " + ape(i)[:3]} }, da},
		{"nombre: una letra (casi todo coincide)", texto, 100 * time.Millisecond, func(i int) obj { return obj{"q": string("aeios"[i%5])} }, hay},
		{"número en la búsqueda de texto", texto, 100 * time.Millisecond, func(i int) obj { return obj{"q": fmt.Sprintf("%07d", i*397%clientes+1)} }, da},
		{"sin coincidencias", texto, 100 * time.Millisecond, func(i int) obj { return obj{"q": fmt.Sprintf("zzz%d", i)} }, func(d obj) bool { return !hay(d) }},
		{"listado sin texto", texto, 100 * time.Millisecond, func(int) obj { return obj{"q": nil} }, hay},
	} {
		dur := make([]time.Duration, 0, n)
		for i := range n + 10 { // las 10 primeras calientan conexiones y cachés
			vars := c.vars(i)
			ini := time.Now()
			d := a.gql(t, token, c.consulta, vars)
			if i >= 10 {
				dur = append(dur, time.Since(ini))
			}
			if !c.ok(d) {
				t.Fatalf("%s %v: %v", c.nombre, vars, d)
			}
		}
		slices.Sort(dur)
		p50, p95 := dur[n/2], dur[n*95/100]
		t.Logf("%-40s p50 %6.2f ms  p95 %6.2f ms  (umbral %v)", c.nombre, ms(p50), ms(p95), c.umbral)
		if p95 >= c.umbral {
			t.Errorf("%s: p95 %v ≥ %v (CLI-NF1)", c.nombre, p95, c.umbral)
		}
	}
}

// Kit de seguridad (02 T5) sobre /graphql: autenticación en HTTP; permiso por
// resolver (FORBIDDEN en errors[] → Prohibido); tenant cruzado sin datos.
func TestGraphQL_Seguridad(t *testing.T) {
	a := nuevaAPI(t)
	tA, tB := testkit.TenantA, testkit.TenantB
	id := a.crearOK(t, tA, doc("6", rucA))
	a.sembrarSQL(t, tA, variosSQL)
	a.sembrarSQL(t, tB, variosSQL)
	var variosA string
	a.consultar(t, tA, "SELECT id::text FROM clientes WHERE es_clientes_varios", nil, &variosA)
	for nombre, c := range map[string]struct {
		consulta string
		ajeno    func(d obj) bool // la otra empresa no ve lo de A
	}{
		"clientes":            {`{ clientes { total } }`, func(d obj) bool { return campo(d, "clientes", "total") == 1.0 }}, // solo su "Clientes varios"
		"cliente":             {`{ cliente(id: "` + id + `") { id } }`, func(d obj) bool { return d["cliente"] == nil }},
		"clientePorDocumento": {`{ clientePorDocumento(tipoDocumento: "6", numero: "` + rucA + `") { id } }`, func(d obj) bool { return d["clientePorDocumento"] == nil }},
		"clientesVarios":      {`{ clientesVarios { id } }`, func(d obj) bool { return campo(d, "clientesVarios", "id") != variosA }},
		"_entities": {`{ _entities(representations: [{__typename: "Cliente", id: "` + id + `"}]) { ... on Cliente { id } } }`,
			func(d obj) bool { return campo(d, "_entities", 0) == nil }},
	} {
		t.Run(nombre, func(t *testing.T) {
			authkit.Suite{
				IdP: a.idp, Valido: a.idp.Usuario(tA, "cajero"), SinPermiso: a.idp.Usuario(tA, "rol-desconocido"),
				Llamar: func(t *testing.T, token string) authkit.Resultado {
					estado, r := a.post(t, token, c.consulta, nil)
					var codigo any
					if len(r.Errors) > 0 {
						codigo = r.Errors[0].Extensions["code"]
					}
					switch {
					case estado == http.StatusUnauthorized:
						return authkit.NoAutenticado
					case estado == http.StatusForbidden, codigo == graphqlapi.CodigoProhibido:
						return authkit.Prohibido
					case estado >= 500, codigo == graphqlapi.CodigoInterno:
						return authkit.ErrorServidor
					}
					return authkit.Aceptado
				},
				TenantCruzado: func(t *testing.T, token string) {
					if d := a.gql(t, token, c.consulta, nil); !c.ajeno(d) {
						t.Fatalf("la empresa B ve datos de A: %v", d)
					}
				},
			}.Ejecutar(t)
		})
	}
}

// CLI-NF3 en las lecturas: ni una búsqueda, ni una consulta inválida, ni un
// error interno dejan datos personales en los logs. No es paralela: cambia el
// logger global.
func TestLecturas_LogsSinDatosPersonales(t *testing.T) {
	a := levantarAPI(t)
	var buf bytes.Buffer
	var mu sync.Mutex
	previo := slog.Default()
	slog.SetDefault(obs.NewJSONLogger(escritor{&mu, &buf}, slog.LevelDebug))
	t.Cleanup(func() { slog.SetDefault(previo) })
	a.montar(t) // con el logger nuevo
	c := clienteGRPC(t, a)

	tA := testkit.TenantA
	id := a.crearOK(t, tA, doc("1", "45678912", obj{"nombre": "Zoila Privada", "correos": []string{"zoila@privada.example"}, "telefono": "987654321"}))
	token, svc := a.token(tA, "vendedor"), a.comoServicio(t.Context(), "svc-ventas")
	porGQL := func() (errores int) {
		for _, q := range []string{
			`{ clientes(buscar: "Zoila") { items { nombre correos } } }`, `{ clientePorDocumento(tipoDocumento: "1", numero: "45678912") { nombre } }`,
			`{ cliente(id: "` + id + `") { nombre } }`, `{ clientes(buscar: "Zoila 45678912", tamano: 0) { total } }`, `{ clientes(buscar: "Zoila", tamano: "45678912") { total } }`,
		} {
			// Una consulta mal formada (tamano de texto) da 422 de gqlgen.
			if estado, r := a.post(t, token, q, nil); estado != http.StatusOK || len(r.Errors) > 0 {
				errores++
			}
		}
		return errores
	}
	porGRPC := func() (errores int) {
		if _, err := c.ObtenerClientes(svc, &pb.ObtenerClientesRequest{TenantId: tA.String(), Ids: []string{id}}); err != nil {
			errores++
		}
		if _, err := listarGRPC(svc, c, tA); err != nil {
			errores++
		}
		return errores
	}
	if g, r := porGQL(), porGRPC(); g != 2 || r != 0 { // las dos consultas inválidas
		t.Fatalf("%d errores de GraphQL y %d de gRPC", g, r)
	}
	if _, err := testkit.Pool(t, a.bd.Owner).Exec(t.Context(), `ALTER TABLE clientes RENAME COLUMN telefono TO tel`); err != nil {
		t.Fatal(err)
	}
	if g, r := porGQL(), porGRPC(); g != 5 || r != 2 {
		t.Fatalf("con la BD rota: %d errores de GraphQL y %d de gRPC", g, r)
	}
	mu.Lock()
	salida := buf.String()
	mu.Unlock()
	if !strings.Contains(salida, "error en el subgrafo") || !strings.Contains(salida, "error en el gRPC") {
		t.Fatalf("no se capturaron los errores internos:\n%s", salida)
	}
	for _, dato := range []string{"45678912", "Zoila", "privada.example", "987654321"} {
		if strings.Contains(salida, dato) {
			t.Errorf("los logs contienen %q", dato)
		}
	}
}
