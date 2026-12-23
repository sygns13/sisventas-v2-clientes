// Integración HTTP → aplicación → PostgreSQL (RLS) de los clientes
// (05-clientes T4, H-CLI-01), con tokens del IdP falso de
// libs-go/auth/testkit (dos tenants), el kit de seguridad y la validación de
// los eventos del outbox contra los JSON Schema del contrato.
package integracion_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
	authkit "github.com/sygns13/sisventas-v2-libs-go/auth/testkit"
	"github.com/sygns13/sisventas-v2-libs-go/httpx"
	"github.com/sygns13/sisventas-v2-libs-go/idem"
	"github.com/sygns13/sisventas-v2-libs-go/obs"
	"github.com/sygns13/sisventas-v2-libs-go/testkit"

	graphqlapi "github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/graphql"
	httpapi "github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/http"
	"github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/pg"
	"github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-clientes/internal/contratos"
	"github.com/sygns13/sisventas-v2-clientes/internal/permisos"
)

const (
	rucA = "20131312955"
	rucB = "20100047218"
)

type obj = map[string]any

type api struct {
	entorno
	idp   *authkit.IdP
	h     http.Handler
	repo  *pg.Repositorio
	srv   *aplicacion.Servicio
	relay *pgxpool.Pool
}

// nuevaAPI levanta una BD migrada (sin datos de tenant) y el handler HTTP
// real. Al terminar, todo evento del outbox debe cumplir su JSON Schema.
func nuevaAPI(t *testing.T) *api {
	t.Helper()
	if testing.Short() {
		t.Skip("integración: requiere Docker")
	}
	t.Parallel()
	return levantarAPI(t)
}

// levantarAPI es nuevaAPI sin t.Parallel: para la prueba que cambia el logger global.
func levantarAPI(t *testing.T) *api {
	t.Helper()
	if testing.Short() {
		t.Skip("integración: requiere Docker")
	}
	a := &api{entorno: nuevoEntorno(t), idp: authkit.NuevoIdP(t)}
	a.relay = testkit.Pool(t, a.bd.Relay)
	a.repo = pg.NuevoRepositorio(a.app)
	a.montar(t)
	val, err := contratos.NuevoValidador("../../contratos/eventos")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		evs := a.eventos(t)
		for _, e := range evs {
			if err := val.Validar(e.tipo, e.payload); err != nil {
				t.Errorf("evento %s no cumple su JSON Schema: %v", e.tipo, err)
			}
		}
		t.Logf("contrato: %d eventos validados contra su JSON Schema", len(evs))
	})
	return a
}

// montar arma el servicio y el handler con esas opciones. httpx toma el logger
// global al construirlo.
func (a *api) montar(t *testing.T, opciones ...aplicacion.Opcion) {
	t.Helper()
	cfg := a.idp.Config()
	cfg.Politica = permisos.Politica()
	v, err := auth.NewVerifier(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	a.srv = aplicacion.NuevoServicio(a.repo, opciones...)
	a.h = httpx.Handler(httpx.Config{}, httpapi.Rutas(httpapi.Opciones{
		Autenticacion: auth.HTTPMiddleware(v),
		Idempotencia:  idem.Middleware(a.app, idem.Opciones{}),
		Clientes:      a.srv,
		GraphQL:       graphqlapi.Handler(aplicacion.NuevasConsultas(pg.NuevoLector(a.app))),
	}))
}

func (a *api) token(tid uuid.UUID, rol string) string {
	return a.idp.Firmar(a.idp.Usuario(tid, rol).Con("sub", "sub-"+tid.String()[35:]))
}

type resp struct {
	*httptest.ResponseRecorder
	t *testing.T
}

// llamar sin t.Fatal: se puede usar desde otras goroutines.
func (a *api) llamar(t *testing.T, metodo, ruta, token, cuerpo string, cab ...string) resp {
	req := httptest.NewRequestWithContext(t.Context(), metodo, httpapi.Prefijo+ruta, strings.NewReader(cuerpo))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(cab); i += 2 {
		req.Header.Set(cab[i], cab[i+1])
	}
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	return resp{rec, t}
}

func (r resp) estado(want int) resp {
	r.t.Helper()
	if r.Code != want {
		r.t.Fatalf("estado %d, se esperaba %d: %s", r.Code, want, r.Body)
	}
	return r
}

func (r resp) json() obj {
	r.t.Helper()
	var m obj
	if err := json.Unmarshal(r.Body.Bytes(), &m); err != nil {
		r.t.Fatal(err)
	}
	return m
}

// errores exige 422 y que los campos con error sean exactamente esos.
func (r resp) errores(campos ...string) obj {
	r.t.Helper()
	m := r.estado(http.StatusUnprocessableEntity).json()
	errs, _ := m["errors"].(obj)
	if len(errs) != len(campos) {
		r.t.Fatalf("errores %v, se esperaban %v", errs, campos)
	}
	for _, c := range campos {
		if errs[c] == nil {
			r.t.Fatalf("errores %v, falta %s", errs, c)
		}
	}
	return m
}

func js(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// doc: cuerpo mínimo de un cliente, con cambios.
func doc(tipo, numero string, cambios ...obj) string {
	m := obj{"tipoDocumento": tipo, "numeroDocumento": numero, "nombre": "Cliente " + numero}
	for _, c := range cambios {
		maps.Copy(m, c)
	}
	return js(m)
}

func (a *api) crear(t *testing.T, tid uuid.UUID, cuerpo string) resp {
	return a.llamar(t, http.MethodPost, "/clientes", a.token(tid, "vendedor"), cuerpo, "Idempotency-Key", uuid.NewString())
}

func (a *api) crearOK(t *testing.T, tid uuid.UUID, cuerpo string) string {
	t.Helper()
	return a.crear(t, tid, cuerpo).estado(http.StatusCreated).json()["id"].(string)
}

func (a *api) modificarComo(t *testing.T, tid uuid.UUID, rol, id string, version int, cuerpo string) resp {
	return a.llamar(t, http.MethodPut, "/clientes/"+id, a.token(tid, rol), cuerpo, "If-Match", fmt.Sprintf("%q", fmt.Sprint(version)))
}

func (a *api) modificar(t *testing.T, tid uuid.UUID, id string, version int, cuerpo string) resp {
	return a.modificarComo(t, tid, "vendedor", id, version, cuerpo)
}

func (a *api) accion(t *testing.T, tid uuid.UUID, id, accion string) resp {
	return a.llamar(t, http.MethodPost, "/clientes/"+id+"/"+accion, a.token(tid, "vendedor"), "")
}

type evento struct {
	tipo, agregado string
	tenant         uuid.UUID
	version        int
	data           obj
	payload        []byte
}

// eventos devuelve el outbox en orden (rol relay).
func (a *api) eventos(t *testing.T) []evento {
	t.Helper()
	filas, err := a.relay.Query(context.WithoutCancel(t.Context()), `SELECT tipo, tenant_id, payload FROM outbox ORDER BY creado_en, id`)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(filas, func(f pgx.CollectableRow) (e evento, err error) {
		if err = f.Scan(&e.tipo, &e.tenant, &e.payload); err != nil {
			return e, err
		}
		var sobre struct {
			Subject          string `json:"subject"`
			AggregateVersion int    `json:"aggregateversion"`
			Data             obj    `json:"data"`
		}
		err = json.Unmarshal(e.payload, &sobre)
		e.agregado, e.version, e.data = sobre.Subject, sobre.AggregateVersion, sobre.Data
		return e, err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// consultar lee una fila con la app en el tenant.
func (a *api) consultar(t *testing.T, tid uuid.UUID, s string, args []any, destino ...any) {
	t.Helper()
	if err := a.enTenant(t.Context(), tid, func(tx pgx.Tx) error {
		return tx.QueryRow(t.Context(), s, args...).Scan(destino...)
	}); err != nil {
		t.Fatal(err)
	}
}

func (a *api) sembrarSQL(t *testing.T, tid uuid.UUID, s string, args ...any) {
	t.Helper()
	if _, err := a.exec(t.Context(), tid, s, args...); err != nil {
		t.Fatal(err)
	}
}

func (a *api) version(t *testing.T, tid uuid.UUID, id string) (v int) {
	t.Helper()
	a.consultar(t, tid, "SELECT version FROM clientes WHERE id = $1", []any{id}, &v)
	return v
}

// H-CLI-01: ciclo completo con dos tenants.
func TestClientes_Ciclo(t *testing.T) {
	a := nuevaAPI(t)
	tA, tB := testkit.TenantA, testkit.TenantB
	alta := a.crear(t, tA, doc("6", " 2013 1312955 ", obj{
		"nombre": " Comercial Los Andes S.A.C. ", "nombreComercial": "Los Andes", "direccion": "Av. Grau 123",
		"ubigeo": "150101", "correos": []string{"compras@losandes.example"}, "telefono": "014445566",
	})).estado(http.StatusCreated)
	m := alta.json()
	id := m["id"].(string)
	if alta.Header().Get("ETag") != `"1"` || alta.Header().Get("Location") != httpapi.Prefijo+"/clientes/"+id {
		t.Fatalf("%v", alta.Header())
	}
	want := obj{
		"id": id, "tipoDocumento": "6", "numeroDocumento": rucA, "nombre": "Comercial Los Andes S.A.C.",
		"nombreComercial": "Los Andes", "direccion": "Av. Grau 123", "ubigeo": "150101",
		"correos": []any{"compras@losandes.example"}, "telefono": "014445566", "esClientesVarios": false,
		"condicionSunat": "DESCONOCIDO", "estadoContribuyente": nil, "condicionConsultadaEn": nil,
		"credito": obj{"linea": "0", "usado": "0", "disponible": "0", "bloqueado": true, "bloqueoManual": false, "motivoBloqueo": "SIN_LINEA"},
		"activo":  true, "version": 1.0,
	}
	if js(m) != js(want) {
		t.Fatalf("%s\nse esperaba\n%s", js(m), js(want))
	}

	// Otra empresa puede tener el mismo documento, y no toca el de A (404).
	idB := a.crearOK(t, tB, doc("6", rucA))
	a.modificar(t, tB, id, 1, doc("6", rucA)).estado(http.StatusNotFound)
	a.accion(t, tB, id, "desactivar").estado(http.StatusNotFound)
	a.accion(t, tB, id, "activar").estado(http.StatusNotFound)

	// Modificar: If-Match, y PUT reemplaza todo (lo omitido queda en null).
	a.modificar(t, tA, id, 7, doc("6", rucA)).estado(http.StatusPreconditionFailed)
	r := a.modificar(t, tA, id, 1, doc("6", rucA)).estado(http.StatusOK)
	if n := r.json(); r.Header().Get("ETag") != `"2"` || n["direccion"] != nil || len(n["correos"].([]any)) != 0 || n["version"] != 2.0 {
		t.Fatalf("%v", n)
	}

	// Desactivar y activar, idempotentes; uno inactivo también se modifica y no se activa solo.
	a.accion(t, tA, id, "desactivar").estado(204)
	a.accion(t, tA, id, "desactivar").estado(204)
	if n := a.modificar(t, tA, id, 3, doc("6", rucA)).estado(200).json(); n["activo"] != false {
		t.Fatalf("%v", n)
	}
	a.accion(t, tA, id, "activar").estado(204)

	// Eventos: uno por cambio, con el estado completo, la versión y el tenant.
	var propios []evento
	for _, e := range a.eventos(t) {
		if e.agregado == id {
			propios = append(propios, e)
		} else if e.agregado != idB || e.tenant != tB {
			t.Errorf("evento ajeno %s de %s", e.agregado, e.tenant)
		}
	}
	if len(propios) != 5 || js(propios[0].data) != js(want) {
		t.Fatalf("%d eventos", len(propios))
	}
	for i, e := range propios {
		tipo := aplicacion.TipoClienteActualizado
		if i == 0 {
			tipo = aplicacion.TipoClienteRegistrado
		}
		if e.tipo != tipo || e.version != i+1 || e.data["version"] != float64(i+1) || e.tenant != tA || e.data["activo"] != (i != 2 && i != 3) {
			t.Errorf("evento %d: %+v", i, e)
		}
	}
	var creado, actualizado string
	a.consultar(t, tA, "SELECT creado_por, actualizado_por FROM clientes WHERE id = $1", []any{id}, &creado, &actualizado)
	if creado != "sub-a" || actualizado != "sub-a" {
		t.Errorf("creado por %q, actualizado por %q", creado, actualizado)
	}
}

// Idempotency-Key: repetir el alta no crea dos ni publica dos veces.
func TestClientes_Idempotencia(t *testing.T) {
	a := nuevaAPI(t)
	tok := a.token(testkit.TenantA, "cajero")
	r1 := a.llamar(t, "POST", "/clientes", tok, doc("1", "12345678"), "Idempotency-Key", "k1").estado(201)
	r2 := a.llamar(t, "POST", "/clientes", tok, doc("1", "12345678"), "Idempotency-Key", "k1").estado(201)
	if r1.Body.String() != r2.Body.String() || r2.Header().Get("Idempotent-Replayed") != "true" || len(a.eventos(t)) != 1 {
		t.Fatalf("%d eventos, %v", len(a.eventos(t)), r2.Header())
	}
	a.llamar(t, "POST", "/clientes", tok, doc("1", "87654321"), "Idempotency-Key", "k1").estado(422)
	a.llamar(t, "POST", "/clientes", tok, doc("1", "87654321")).estado(400)
}

// CLI-R2 y datos de contacto, con el catálogo 06 real.
func TestClientes_Validacion(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	for _, c := range []struct{ tipo, numero, guardado, condicion string }{
		{"6", rucA, rucA, "DESCONOCIDO"}, {"1", "12345678", "12345678", "NO_APLICA"},
		{"4", "ce 001234", "CE001234", "NO_APLICA"}, {"7", "ab123456", "AB123456", "NO_APLICA"},
		{"0", "12-3456789", "12-3456789", "NO_APLICA"},
	} {
		if m := a.crear(t, tA, doc(c.tipo, c.numero)).estado(201).json(); m["numeroDocumento"] != c.guardado || m["condicionSunat"] != c.condicion {
			t.Errorf("%v: %v", c, m)
		}
	}
	antes := len(a.eventos(t))
	for _, c := range []struct{ tipo, numero, campo string }{
		{"6", "20131312954", "numeroDocumento"}, {"1", "1234567X", "numeroDocumento"},
		{"4", "1234567890123", "numeroDocumento"}, {"7", "AB-1", "numeroDocumento"},
		{"0", "1234567890123456", "numeroDocumento"}, {"0", "-", "numeroDocumento"}, // CLI-R4
		{"Z", "1", "tipoDocumento"},
	} {
		a.crear(t, tA, doc(c.tipo, c.numero)).errores(c.campo)
	}
	a.crear(t, tA, doc("1", "11111111", obj{
		"nombre": " ", "ubigeo": "15", "telefono": strings.Repeat("9", 26), "direccion": "a\x00b",
		"correos": []string{"no-es-correo"}, "nombreComercial": strings.Repeat("x", 501),
	})).errores("nombre", "ubigeo", "telefono", "direccion", "correos", "nombreComercial")
	a.crear(t, tA, doc("1", "11111111", obj{"correos": []string{"a@b.pe", "b@b.pe", "c@b.pe", "d@b.pe"}})).errores("correos")
	if n := len(a.eventos(t)); n != antes {
		t.Fatalf("un rechazo publicó %d eventos", n-antes)
	}
}

// Contraparte v2 de los escenarios de caracterización de T1
// (caracterizacion/escenarios/clientes; ADR-016). El 7 está en
// TestGraphQL_Busqueda.
func TestCaracterizacion_Contrapartes(t *testing.T) {
	a := nuevaAPI(t)
	tA, tB := testkit.TenantA, testkit.TenantB

	t.Run("1 cliente-documento-repetido: igual, 422 (L1)", func(t *testing.T) {
		id := a.crearOK(t, tA, doc("1", "70000001"))
		if m := a.crear(t, tA, doc("1", "70000001")).errores("numeroDocumento"); m["clienteId"] != id {
			t.Fatalf("%v", m) // R372
		}
		a.crear(t, tA, doc("0", "70000001")).estado(201) // mismo número, otro tipo
		a.accion(t, tA, id, "desactivar").estado(204)    // uno inactivo también ocupa el documento
		if m := a.crear(t, tA, doc("1", "7000 0001")).errores("numeroDocumento"); m["clienteId"] != id {
			t.Fatalf("%v", m)
		}
	})
	t.Run("2 cliente-modificar-documento-de-otro: corregido en sus 3 variantes", func(t *testing.T) {
		uno, otro := a.crearOK(t, tA, doc("1", "70000011")), a.crearOK(t, tA, doc("1", "70000012"))
		// a (como el frontend): 422, y trae cuál es.
		if m := a.modificar(t, tA, otro, 1, doc("1", "70000011")).errores("numeroDocumento"); m["clienteId"] != uno {
			t.Fatalf("%v", m)
		}
		// b (sin empresaId, el legado chocaba con otra empresa): el documento de B no estorba en A.
		a.crearOK(t, tB, doc("1", "70000013"))
		a.modificar(t, tA, otro, 1, doc("1", "70000013")).estado(200)
		// c (empresaId ajeno, el legado aceptaba el duplicado): el cuerpo no lleva empresa.
		a.modificar(t, tA, otro, 2, doc("1", "70000011", obj{"empresaId": 2})).errores("empresaId")
		if v := a.version(t, tA, otro); v != 2 {
			t.Fatalf("versión %d", v)
		}
	})
	t.Run("3 cliente-ruc-formato-invalido: corregido, 422", func(t *testing.T) {
		a.crear(t, tA, doc("6", "2013131295")).errores("numeroDocumento")
	})
	t.Run("4 y 5 cliente-eliminar: sustituidos por la desactivación (CLI-R5)", func(t *testing.T) {
		id := a.crearOK(t, tA, doc("1", "70000041"))
		a.llamar(t, http.MethodDelete, "/clientes/"+id, a.token(tA, "empresa-owner"), "").estado(http.StatusMethodNotAllowed)
		a.accion(t, tA, id, "desactivar").estado(204)
		var activo bool
		a.consultar(t, tA, "SELECT activo FROM clientes WHERE id = $1", []any{id}, &activo)
		if activo {
			t.Fatal("sigue activo")
		}
	})
	t.Run("6 cliente-getbydoc: igual, ahora por tipo y número (L2)", func(t *testing.T) {
		carne, dni := a.crearOK(t, tA, doc("4", "70000061")), a.crearOK(t, tA, doc("1", "70000061"))
		buscar := func(tid uuid.UUID, tipo, numero string) string {
			id, _ := campo(a.gql(t, a.token(tid, "vendedor"), `query($t: ID!, $n: String!) { clientePorDocumento(tipoDocumento: $t, numero: $n) { id } }`,
				obj{"t": tipo, "n": numero}), "clientePorDocumento", "id").(string)
			return id
		}
		if buscar(tA, "4", "70000061") != carne || buscar(tA, "1", " 7000 0061") != dni {
			t.Fatal("no distingue el tipo")
		}
		for _, x := range []string{buscar(tA, "7", "70000061"), buscar(tB, "1", "70000061")} {
			if x != "" {
				t.Fatal(x)
			}
		}
	})
	t.Run("8 cliente-documento-7-caracteres: corregido, longitud por tipo", func(t *testing.T) {
		a.crear(t, tA, doc("1", "7000008")).errores("numeroDocumento")
		a.crear(t, tA, doc("7", "7000008")).estado(201) // el legado exigía 8 a todos
	})
}

// R380: cambiar el documento reinicia la condición SUNAT; con línea de
// crédito exige clientes:credito, para que no sirva de atajo contra NO_HABIDO.
func TestClientes_CambioDeDocumento(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	id := a.crearOK(t, tA, doc("6", rucA))
	noHabido := `UPDATE clientes SET condicion_sunat = 'NO_HABIDO', estado_contribuyente = 'BAJA', condicion_consultada_en = now(), condicion_fuente = 'MANUAL' WHERE id = $1`
	a.sembrarSQL(t, tA, noHabido, id)

	// Mismo documento: conserva la condición.
	if m := a.modificar(t, tA, id, 1, doc("6", rucA)).estado(200).json(); m["condicionSunat"] != "NO_HABIDO" || m["estadoContribuyente"] != "BAJA" {
		t.Fatalf("%v", m)
	}
	// Sin línea, un vendedor puede cambiarlo.
	if m := a.modificar(t, tA, id, 2, doc("6", rucB)).estado(200).json(); m["condicionSunat"] != "DESCONOCIDO" || m["estadoContribuyente"] != nil || m["condicionConsultadaEn"] != nil {
		t.Fatalf("%v", m)
	}
	// Con línea, no; el rechazo no cambia nada.
	a.sembrarSQL(t, tA, noHabido, id)
	a.sembrarSQL(t, tA, `UPDATE clientes SET linea_credito = 1500, credito_usado = 320.5 WHERE id = $1`, id)
	antes := len(a.eventos(t))
	for _, rol := range []string{"vendedor", "cajero"} {
		a.modificarComo(t, tA, rol, id, 3, doc("1", "12345678")).estado(http.StatusForbidden)
	}
	if a.version(t, tA, id) != 3 || len(a.eventos(t)) != antes {
		t.Fatal("el 403 escribió")
	}
	// Los demás datos sí, y el crédito no cambia.
	m := a.modificar(t, tA, id, 3, doc("6", rucB, obj{"nombre": "Otro"})).estado(200).json()
	if cr := m["credito"].(obj); cr["linea"] != "1500.00" || cr["usado"] != "320.50" || cr["disponible"] != "0" || cr["motivoBloqueo"] != "NO_HABIDO" {
		t.Fatalf("%v", m)
	}
	m = a.modificarComo(t, tA, "empresa-admin", id, 4, doc("1", "12345678")).estado(200).json()
	if cr := m["credito"].(obj); m["condicionSunat"] != "NO_APLICA" || cr["linea"] != "1500.00" || cr["disponible"] != "1179.50" || cr["bloqueado"] != false {
		t.Fatalf("%v", m)
	}
}

// R381: un cliente migrado con el documento inválido no se activa hasta corregirlo.
func TestClientes_ActivarMigradoInvalido(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	id := uuid.NewString()
	a.sembrarSQL(t, tA, `INSERT INTO clientes (id, tenant_id, tipo_documento, numero_documento, nombre, condicion_sunat, activo, legacy_id)
	                     VALUES ($1, '{T}', '1', '1234567', 'Migrado', 'NO_APLICA', false, 7)`, id)
	a.accion(t, tA, id, "activar").errores("numeroDocumento")
	a.accion(t, tA, id, "desactivar").estado(204) // sin cambio
	a.modificar(t, tA, id, 1, doc("1", "1234567")).errores("numeroDocumento")
	a.modificar(t, tA, id, 1, doc("1", "12345678")).estado(200)
	a.accion(t, tA, id, "activar").estado(204)
	if v := a.version(t, tA, id); v != 3 {
		t.Fatalf("versión %d", v)
	}
}

const n = 8 // peticiones a la vez en las pruebas de carreras

func enParalelo(fn func(i int) resp) (estados map[int]int, rs []resp) {
	var wg sync.WaitGroup
	rs = make([]resp, n)
	for i := range n {
		wg.Go(func() { rs[i] = fn(i) })
	}
	wg.Wait()
	estados = map[int]int{}
	for _, r := range rs {
		estados[r.Code]++
	}
	return estados, rs
}

// Carreras: la restricción única y el bloqueo de fila sostienen las reglas.
func TestClientes_Concurrencia(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	// n altas del mismo documento: una; el resto 422 con el id de la que ganó, nunca 500.
	c, rs := enParalelo(func(int) resp { return a.crear(t, tA, doc("6", rucA)) })
	if c[201] != 1 || c[422] != n-1 {
		t.Fatalf("altas: %v", c)
	}
	var id string
	a.consultar(t, tA, "SELECT id::text FROM clientes", nil, &id)
	for _, r := range rs {
		if r.Code == 422 && r.json()["clienteId"] != id {
			t.Errorf("clienteId: %s", r.Body)
		}
	}
	// n modificaciones con la misma versión: una; el resto 412.
	if c, _ = enParalelo(func(i int) resp { return a.modificar(t, tA, id, 1, doc("6", rucA, obj{"nombre": fmt.Sprint("N", i)})) }); c[200] != 1 || c[412] != n-1 {
		t.Errorf("If-Match: %v", c)
	}
	// n clientes que toman a la vez el mismo documento: uno.
	var ids []string
	for i := range n {
		ids = append(ids, a.crearOK(t, tA, doc("1", fmt.Sprint(10000000+i))))
	}
	if c, _ = enParalelo(func(i int) resp { return a.modificar(t, tA, ids[i], 1, doc("6", rucB)) }); c[200] != 1 || c[422] != n-1 {
		t.Errorf("documento al modificar: %v", c)
	}
	if evs := len(a.eventos(t)); evs != 1+1+n+1 {
		t.Errorf("%d eventos", evs)
	}
}

// Kit de seguridad de 02 T5 en cada comando (CLI-NF4).
func TestClientes_Seguridad(t *testing.T) {
	a := nuevaAPI(t)
	conProveedor(t, a) // sin él, las rutas de consulta responden 503
	id := a.crearOK(t, testkit.TenantA, doc("6", rucA))
	for _, c := range []struct{ metodo, ruta string }{
		{http.MethodPost, "/clientes"}, {http.MethodPut, "/clientes/" + id},
		{http.MethodPost, "/clientes/" + id + "/activar"}, {http.MethodPost, "/clientes/" + id + "/desactivar"},
		{http.MethodPost, "/clientes/" + id + "/condicion-sunat/actualizar"}, {http.MethodGet, "/contribuyentes/" + rucA},
	} {
		t.Run(c.metodo+c.ruta, func(t *testing.T) {
			authkit.Suite{
				IdP:        a.idp,
				Llamar:     authkit.LlamadaHTTP(a.h, c.metodo, httpapi.Prefijo+c.ruta),
				Valido:     a.idp.Usuario(testkit.TenantA, "vendedor"),
				SinPermiso: a.idp.Usuario(testkit.TenantA, "almacenero"),
				TenantCruzado: func(t *testing.T, token string) {
					a.llamar(t, http.MethodPost, "/clientes/"+id+"/desactivar", token, "").estado(http.StatusNotFound)
					a.llamar(t, http.MethodPut, "/clientes/"+id, token, doc("6", rucA), "If-Match", `"1"`).estado(http.StatusNotFound)
				},
			}.Ejecutar(t)
		})
	}
}

// CLI-NF3: ni un alta, ni un rechazo, ni un error interno dejan datos
// personales en los logs. No es paralela: cambia el logger global.
func TestClientes_LogsSinDatosPersonales(t *testing.T) {
	a := levantarAPI(t)
	var buf bytes.Buffer
	var mu sync.Mutex
	previo := slog.Default()
	slog.SetDefault(obs.NewJSONLogger(escritor{&mu, &buf}, slog.LevelDebug))
	t.Cleanup(func() { slog.SetDefault(previo) })
	a.montar(t) // con el logger nuevo

	tA := testkit.TenantA
	datos := obj{"nombre": "Zoila Privada", "correos": []string{"zoila@privada.example"}, "telefono": "987654321", "direccion": "Jr. Secreto 9"}
	id := a.crearOK(t, tA, doc("1", "45678912", datos))
	a.crear(t, tA, doc("1", "45678912", datos)).estado(422)
	a.modificar(t, tA, id, 1, doc("1", "4567891", datos)).estado(422)
	a.modificar(t, tA, id, 1, doc("1", "45678912", datos)).estado(200)
	// Error de la BD con la fila en el detalle (restricción violada) → 500.
	if _, err := testkit.Pool(t, a.bd.Owner).Exec(t.Context(), `ALTER TABLE clientes ADD CONSTRAINT prueba CHECK (telefono <> '987654321') NOT VALID`); err != nil {
		t.Fatal(err)
	}
	a.crear(t, tA, doc("1", "45678913", datos)).estado(500)

	mu.Lock()
	salida := buf.String()
	mu.Unlock()
	if !strings.Contains(salida, `"level":"ERROR"`) || !strings.Contains(salida, "23514") {
		t.Fatalf("no se capturó el error interno:\n%s", salida)
	}
	for _, dato := range []string{"4567891", "Zoila", "privada.example", "987654321", "Secreto"} {
		if strings.Contains(salida, dato) {
			t.Errorf("los logs contienen %q", dato)
		}
	}
}

type escritor struct {
	mu *sync.Mutex
	b  *bytes.Buffer
}

func (e escritor) Write(p []byte) (int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.b.Write(p)
}
