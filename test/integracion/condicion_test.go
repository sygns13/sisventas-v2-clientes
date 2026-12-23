// Condición SUNAT (05-clientes T6, H-CLI-03): API, casos de uso, trabajador y
// PostgreSQL reales contra el simulador HTTP del proveedor. El reloj lo mueve
// la prueba, para no esperar los reintentos.
package integracion_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	authkit "github.com/sygns13/sisventas-v2-libs-go/auth/testkit"
	"github.com/sygns13/sisventas-v2-libs-go/obs"
	"github.com/sygns13/sisventas-v2-libs-go/testkit"

	"github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/consulta"
	httpapi "github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/http"
	"github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/pg"
	"github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-clientes/internal/simulador"
	"github.com/sygns13/sisventas-v2-clientes/internal/trabajador"
)

// proveedorFalso: el simulador con un interruptor, y el reloj del servicio.
type proveedorFalso struct {
	a        *api
	caido    atomic.Bool
	llamadas atomic.Int64
	reloj    atomic.Pointer[time.Time]
	trab     *trabajador.Trabajador
}

func (p *proveedorFalso) ahora() time.Time { return *p.reloj.Load() }

func (p *proveedorFalso) avanzar(d time.Duration) { p.reloj.Store(new(p.ahora().Add(d))) }

// ciclo del trabajador, como en main.
func (p *proveedorFalso) ciclo(t *testing.T) {
	t.Helper()
	if err := p.trab.Ciclo(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// conProveedor arma la API con el adaptador "api" contra el simulador. Son las
// 01:00 en Lima: el ciclo diario (03:00) aún no toca.
func conProveedor(t *testing.T, a *api) *proveedorFalso {
	t.Helper()
	p := &proveedorFalso{a: a}
	p.reloj.Store(new(time.Date(2026, 12, 23, 1, 0, 0, 0, aplicacion.Lima)))
	sim := simulador.Nuevo(simulador.Token)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.llamadas.Add(1)
		if p.caido.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		sim.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	ad, err := consulta.Nuevo(consulta.Config{
		Proveedor: consulta.ProveedorAPI, URL: srv.URL, Token: simulador.Token, RPS: 1000, Timeout: 300 * time.Millisecond,
		BreakerFallos: 100, BreakerPausa: time.Second, // el breaker se prueba en el adaptador
	}, "local")
	if err != nil {
		t.Fatal(err)
	}
	a.montar(t, aplicacion.ConConsulta(ad), aplicacion.ConReloj(p.ahora))
	if p.trab, err = trabajador.Nuevo(a.srv, a.repo.ConBloqueo, trabajador.Config{Cada: time.Second, Hora: "03:00"}); err != nil {
		t.Fatal(err)
	}
	return p
}

// condicion guardada: "CONDICION estado fuente vN pendiente=bool intentos=n".
func (a *api) condicion(t *testing.T, tid uuid.UUID, id string) (s string) {
	t.Helper()
	a.consultar(t, tid, `SELECT format('%s %s %s v%s pendiente=%s intentos=%s', condicion_sunat, coalesce(estado_contribuyente, '-'),
		coalesce(condicion_fuente, '-'), version, condicion_consultar_en IS NOT NULL, condicion_intentos) FROM clientes WHERE id = $1`, []any{id}, &s)
	return s
}

func (a *api) comprobarCondicion(t *testing.T, tid uuid.UUID, id, want string) {
	t.Helper()
	if got := a.condicion(t, tid, id); got != want {
		t.Fatalf("%s, se esperaba %s", got, want)
	}
}

func (a *api) registrarCondicion(t *testing.T, tid uuid.UUID, rol, id string, version int, cuerpo obj) resp {
	return a.llamar(t, http.MethodPut, "/clientes/"+id+"/condicion-sunat", a.token(tid, rol), js(cuerpo), "If-Match", fmt.Sprintf("%q", fmt.Sprint(version)))
}

func (a *api) contribuyente(t *testing.T, tid uuid.UUID, ruc string) resp {
	return a.llamar(t, http.MethodGet, "/contribuyentes/"+ruc, a.token(tid, "vendedor"), "")
}

// "Terminado cuando" 1: el registro con RUC termina HABIDO; y cada respuesta
// del simulador (H-CLI-03, R392, R397), en dos empresas.
func TestCondicion_Registro(t *testing.T) {
	a := nuevaAPI(t)
	p := conProveedor(t, a)
	tA, tB := testkit.TenantA, testkit.TenantB
	casos := map[string]string{ // caso del simulador → lo que queda
		"77": "HABIDO ACTIVO API v2 pendiente=f intentos=0",
		"01": "NO_HABIDO ACTIVO API v2 pendiente=f intentos=0",
		"02": "DESCONOCIDO ACTIVO API v2 pendiente=f intentos=0", // NO HALLADO
		"03": "HABIDO BAJA DE OFICIO API v2 pendiente=f intentos=0",
		"04": "DESCONOCIDO - API v1 pendiente=f intentos=0", // no figura: sin reintento
		"50": "DESCONOCIDO - - v1 pendiente=t intentos=1",
		"99": "DESCONOCIDO - - v1 pendiente=t intentos=1", // más de lo que se espera
	}
	ids := map[string]string{}
	for caso := range casos {
		m := a.crear(t, tA, doc("6", simulador.RUC(1, caso), obj{"nombre": "Mi nombre", "direccion": "Mi dirección"})).estado(201).json()
		if m["condicionSunat"] != "DESCONOCIDO" {
			t.Fatalf("%v", m)
		}
		ids[caso] = m["id"].(string)
	}
	idB := a.crearOK(t, tB, doc("6", simulador.RUC(1, "01")))
	dni := a.crearOK(t, tA, doc("1", "12345678"))
	if p.llamadas.Load() != 0 {
		t.Fatal("el alta llamó al proveedor")
	}

	p.ciclo(t)
	for caso, want := range casos {
		if got := a.condicion(t, tA, ids[caso]); got != want {
			t.Errorf("%s: %s, se esperaba %s", caso, got, want)
		}
	}
	a.comprobarCondicion(t, tB, idB, casos["01"])
	a.comprobarCondicion(t, tA, dni, "NO_APLICA - - v1 pendiente=f intentos=0")

	// Un evento por cambio, en su empresa, con la condición; los datos del usuario no cambian (R393).
	n := 0
	for _, e := range a.eventos(t) {
		if e.tipo != aplicacion.TipoClienteActualizado {
			continue
		}
		n++
		if e.agregado == idB != (e.tenant == tB) || e.version != 2 || e.data["condicionConsultadaEn"] == nil {
			t.Errorf("%+v", e)
		}
		if e.agregado == ids["77"] && (e.data["condicionSunat"] != "HABIDO" || e.data["nombre"] != "Mi nombre" || e.data["direccion"] != "Mi dirección") {
			t.Errorf("%v", e.data)
		}
	}
	if n != 5 {
		t.Errorf("%d eventos de cambio, se esperaban 5", n)
	}
	var actor string
	a.consultar(t, tA, "SELECT actualizado_por FROM clientes WHERE id = $1", []any{ids["77"]}, &actor)
	if actor != "sub-a" {
		t.Errorf("actualizado por %q", actor)
	}
	// Nada más que hacer: el siguiente ciclo no llama.
	antes := p.llamadas.Load()
	if p.ciclo(t); p.llamadas.Load() != antes {
		t.Error("volvió a consultar sin que tocara")
	}
}

// "Terminado cuando" 2: con el proveedor caído el registro funciona y queda
// DESCONOCIDO, y el reintento lo corrige.
func TestCondicion_ProveedorCaido(t *testing.T) {
	a := nuevaAPI(t)
	p := conProveedor(t, a)
	tA := testkit.TenantA
	p.caido.Store(true)
	ruc := simulador.RUC(2, "77")
	a.contribuyente(t, tA, ruc).estado(http.StatusServiceUnavailable)
	id := a.crearOK(t, tA, doc("6", ruc))
	p.ciclo(t)
	a.comprobarCondicion(t, tA, id, "DESCONOCIDO - - v1 pendiente=t intentos=1")
	p.avanzar(time.Minute)
	p.ciclo(t)
	a.comprobarCondicion(t, tA, id, "DESCONOCIDO - - v1 pendiente=t intentos=2")
	p.caido.Store(false)
	p.avanzar(time.Minute)
	p.ciclo(t) // toca a los 2 minutos
	a.comprobarCondicion(t, tA, id, "DESCONOCIDO - - v1 pendiente=t intentos=2")
	p.avanzar(time.Minute)
	p.ciclo(t)
	a.comprobarCondicion(t, tA, id, "HABIDO ACTIVO API v2 pendiente=f intentos=0")

	// 429: el proveedor pide esperar; no cuenta como intento y no se llama por los demás.
	limite, otro := a.crearOK(t, tA, doc("6", simulador.RUC(2, "29"))), ""
	p.avanzar(time.Second)
	otro = a.crearOK(t, tA, doc("6", simulador.RUC(3, "77")))
	antes := p.llamadas.Load()
	p.ciclo(t)
	p.ciclo(t)
	a.comprobarCondicion(t, tA, limite, "DESCONOCIDO - - v1 pendiente=t intentos=0")
	a.comprobarCondicion(t, tA, otro, "DESCONOCIDO - - v1 pendiente=t intentos=0")
	if p.llamadas.Load() != antes+1 {
		t.Errorf("%d llamadas tras el 429", p.llamadas.Load()-antes)
	}
}

// GET /contribuyentes/{ruc} y la caché global de 24 h.
func TestCondicion_Prellenado(t *testing.T) {
	a := nuevaAPI(t)
	p := conProveedor(t, a)
	tA, tB := testkit.TenantA, testkit.TenantB
	ruc := simulador.RUC(4, "01")
	r := a.contribuyente(t, tA, ruc).estado(200)
	want := obj{
		"ruc": ruc, "razonSocial": "EMPRESA SIMULADA " + ruc[2:10] + " S.A.C.", "direccion": "AV. SIMULADA NRO 123", "ubigeo": "150101",
		"condicionSunat": "NO_HABIDO", "estadoContribuyente": "ACTIVO",
	}
	m := r.json()
	delete(m, "consultadoEn")
	if js(m) != js(want) {
		t.Fatalf("%s", js(m))
	}
	// La otra empresa usa la misma caché, y el alta nace con la condición.
	a.contribuyente(t, tB, ruc).estado(200)
	if m := a.crear(t, tB, doc("6", ruc)).estado(201).json(); m["condicionSunat"] != "NO_HABIDO" || m["version"] != 1.0 || p.llamadas.Load() != 1 {
		t.Fatalf("%v (%d llamadas)", m, p.llamadas.Load())
	}
	// Cambiar a ese RUC también la usa.
	id := a.crearOK(t, tA, doc("1", "12345678"))
	if m := a.modificar(t, tA, id, 1, doc("6", ruc)).estado(200).json(); m["condicionSunat"] != "NO_HABIDO" || p.llamadas.Load() != 1 {
		t.Fatalf("%v", m)
	}
	p.avanzar(48 * time.Hour) // vencida (consultado_en es la hora real de la consulta)
	a.sembrarSQL(t, tA, "UPDATE cache_contribuyente SET consultado_en = $1", p.ahora().Add(-25*time.Hour))
	if a.contribuyente(t, tA, ruc).estado(200); p.llamadas.Load() != 2 {
		t.Fatalf("%d llamadas", p.llamadas.Load())
	}

	a.contribuyente(t, tA, simulador.RUC(4, "04")).estado(http.StatusNotFound)
	a.contribuyente(t, tA, "20131312954").errores("ruc")
	inicio := time.Now()
	a.contribuyente(t, tA, simulador.RUC(4, "99")).estado(http.StatusServiceUnavailable)
	if d := time.Since(inicio); d > aplicacion.PlazoPrellenado {
		t.Errorf("tardó %s", d)
	}
	a.llamar(t, http.MethodGet, "/contribuyentes/"+ruc, a.token(tA, "almacenero"), "").estado(http.StatusForbidden)
	var n int
	a.consultar(t, tA, "SELECT count(*) FROM clientes", nil, &n)
	if n != 1 {
		t.Errorf("el prellenado guardó clientes: %d", n)
	}
}

// Registro manual (R378, R394, R398) y "actualizar" (R396).
func TestCondicion_ManualYActualizar(t *testing.T) {
	a := nuevaAPI(t)
	p := conProveedor(t, a)
	tA, tB := testkit.TenantA, testkit.TenantB
	id := a.crearOK(t, tA, doc("6", simulador.RUC(5, "77")))
	a.credito(t, tA, "empresa-owner", id, 1, "1000", false).estado(200)
	actualizar := func(tid uuid.UUID, rol, id string) resp {
		return a.llamar(t, http.MethodPost, "/clientes/"+id+"/condicion-sunat/actualizar", a.token(tid, rol), "")
	}

	noHabido := obj{"condicionSunat": "NO_HABIDO", "estadoContribuyente": "activo"}
	for _, rol := range []string{"vendedor", "cajero"} {
		a.registrarCondicion(t, tA, rol, id, 2, noHabido).estado(http.StatusForbidden)
	}
	a.registrarCondicion(t, tB, "empresa-owner", id, 2, noHabido).estado(http.StatusNotFound)
	a.registrarCondicion(t, tA, "empresa-admin", id, 1, noHabido).estado(http.StatusPreconditionFailed)
	a.registrarCondicion(t, tA, "empresa-admin", id, 2, obj{"condicionSunat": "NO_APLICA"}).errores("condicionSunat")
	m := a.registrarCondicion(t, tA, "empresa-admin", id, 2, noHabido).estado(200).json()
	if m["condicionSunat"] != "NO_HABIDO" || js(m["credito"]) != cr("1000.00", "0", "0", false, "NO_HABIDO") || m["condicionConsultadaEn"] == nil {
		t.Fatalf("%v", m)
	}
	if r := a.registrarCondicion(t, tA, "empresa-admin", id, 3, noHabido).estado(200); r.Header().Get("ETag") != `"3"` {
		t.Fatal(r.Header())
	}
	// Canceló la consulta que dejó el alta: el trabajador no lo pisa.
	p.ciclo(t)
	a.comprobarCondicion(t, tA, id, "NO_HABIDO ACTIVO MANUAL v3 pendiente=f intentos=0")

	// "Actualizar" sí lo reemplaza, sin mirar la caché.
	a.contribuyente(t, tA, simulador.RUC(5, "77")).estado(200)
	n := p.llamadas.Load()
	actualizar(tB, "vendedor", id).estado(http.StatusNotFound)
	actualizar(tA, "vendedor", id).estado(http.StatusAccepted)
	p.ciclo(t)
	a.comprobarCondicion(t, tA, id, "HABIDO ACTIVO API v4 pendiente=f intentos=0")
	if p.llamadas.Load() != n+1 {
		t.Errorf("%d llamadas", p.llamadas.Load()-n)
	}

	// Solo RUC.
	dni := a.crearOK(t, tA, doc("1", "12345678"))
	actualizar(tA, "vendedor", dni).estado(http.StatusUnprocessableEntity)
	a.registrarCondicion(t, tA, "empresa-owner", dni, 1, noHabido).estado(http.StatusUnprocessableEntity)

	// Auditoría: solo el cambio manual.
	var filas string
	a.consultar(t, tA, `SELECT jsonb_agg(jsonb_build_array(actor, antes, despues))::text FROM auditoria_credito WHERE accion = $1`,
		[]any{aplicacion.AccionRegistrarCondicion}, &filas)
	var got any
	_ = json.Unmarshal([]byte(filas), &got)
	if want := js([]any{[]any{"sub-a", obj{"condicionSunat": "DESCONOCIDO", "estadoContribuyente": nil}, obj{"condicionSunat": "NO_HABIDO", "estadoContribuyente": "ACTIVO"}}}); js(got) != want {
		t.Errorf("auditoría %s", js(got))
	}

	// Sin adaptador: manual sí; actualizar y prellenar, 503.
	a.montar(t)
	actualizar(tA, "vendedor", id).estado(http.StatusServiceUnavailable)
	a.contribuyente(t, tA, simulador.RUC(5, "03")).estado(http.StatusServiceUnavailable)
	a.registrarCondicion(t, tA, "empresa-owner", id, 4, noHabido).estado(200)
}

// Ciclo diario (design §5.2): los RUC con línea, de todas las empresas, una vez al día.
func TestCondicion_CicloDiario(t *testing.T) {
	a := nuevaAPI(t)
	p := conProveedor(t, a)
	tA, tB := testkit.TenantA, testkit.TenantB
	conLinea := func(tid uuid.UUID, serie int) string {
		id := a.crearOK(t, tid, doc("6", simulador.RUC(serie, "01")))
		a.credito(t, tid, "empresa-owner", id, 1, "500", false).estado(200)
		a.registrarCondicion(t, tid, "empresa-owner", id, 2, obj{"condicionSunat": "HABIDO"}).estado(200)
		return id
	}
	idA, idB := conLinea(tA, 6), conLinea(tB, 7)
	sinLinea := a.crearOK(t, tA, doc("6", simulador.RUC(8, "01")))
	p.ciclo(t)
	antes := p.llamadas.Load() // la de sinLinea
	p.avanzar(2 * time.Hour)   // 03:00 en Lima
	p.ciclo(t)
	const pasoANoHabido = "NO_HABIDO ACTIVO API v4 pendiente=f intentos=0"
	a.comprobarCondicion(t, tA, idA, pasoANoHabido)
	a.comprobarCondicion(t, tB, idB, pasoANoHabido)
	a.comprobarCondicion(t, tA, sinLinea, "NO_HABIDO ACTIVO API v2 pendiente=f intentos=0")
	if p.llamadas.Load() != antes+2 {
		t.Fatalf("%d llamadas", p.llamadas.Load()-antes)
	}
	// El crédito queda bloqueado y Ventas se entera.
	evs := a.eventos(t)
	if e := evs[len(evs)-1]; js(e.data["credito"]) != cr("500.00", "0", "0", false, "NO_HABIDO") {
		t.Errorf("%v", e.data)
	}
	// Ni más tarde ese día, ni con otra réplica que arranca.
	p.avanzar(20 * time.Hour)
	p.ciclo(t)
	if p.llamadas.Load() != antes+2 {
		t.Error("repitió el ciclo del día")
	}
	p.avanzar(4 * time.Hour) // día siguiente, 03:00
	p.ciclo(t)
	if p.llamadas.Load() != antes+4 {
		t.Errorf("no corrió al día siguiente: %d", p.llamadas.Load()-antes)
	}
	a.comprobarCondicion(t, tA, idA, pasoANoHabido) // igual: ni versión ni evento
	if n := len(a.eventos(t)); n != len(evs) {
		t.Errorf("%d eventos de más", n-len(evs))
	}
}

// Dos réplicas a la vez: una sola trabaja. Y las funciones que cruzan
// empresas no dan más que ids y conteos.
func TestCondicion_ReplicasYPrivilegios(t *testing.T) {
	a := nuevaAPI(t)
	p := conProveedor(t, a)
	tA, tB := testkit.TenantA, testkit.TenantB
	a.crearOK(t, tA, doc("6", rucA))
	a.crearOK(t, tB, doc("6", rucB))
	dentro := false
	if ok, err := a.repo.ConBloqueo(t.Context(), func(ctx context.Context) error {
		dentro = true
		otra, err := pg.NuevoRepositorio(a.app).ConBloqueo(ctx, func(context.Context) error { t.Error("las dos trabajan"); return nil })
		if otra {
			t.Error("la otra obtuvo el bloqueo")
		}
		return err
	}); !ok || err != nil || !dentro {
		t.Fatal(ok, err)
	}
	if n, err := a.repo.TotalDesconocida(t.Context()); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	var wg sync.WaitGroup
	for range 4 { // el bloqueo se libera: algún ciclo hace todo, sin repetir
		wg.Go(func() {
			if err := p.trab.Ciclo(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n, err := a.repo.TotalDesconocida(t.Context()); err != nil || n != 0 || p.llamadas.Load() != 2 {
		t.Fatal(n, err, p.llamadas.Load())
	}
	// La política del owner no abre la tabla a la app.
	var n int
	if err := a.app.QueryRow(t.Context(), "SELECT count(*) FROM clientes").Scan(&n); err != nil || n != 0 {
		t.Fatalf("la app ve %d clientes sin empresa, %v", n, err)
	}
	if _, err := a.exec(t.Context(), tA, "UPDATE clientes SET condicion_consultar_en = now(), tipo_documento = '1', condicion_sunat = 'NO_APLICA'"); err == nil {
		t.Error("consulta pendiente sin RUC")
	}
}

// 00003: los RUC que ya estaban sin consultar quedan pendientes, y la RLS sigue forzada.
func TestMigracion_CondicionPendiente(t *testing.T) {
	e := nuevoEntorno(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	if _, err := proveedor(t, e.bd.Owner).DownTo(ctx, 2); err != nil {
		t.Fatal(err)
	}
	for i, fila := range []string{"'6', '" + rucA + "', 'DESCONOCIDO'", "'6', '" + rucB + "', 'HABIDO'", "'1', '12345678', 'NO_APLICA'"} {
		for _, tid := range []uuid.UUID{testkit.TenantA, testkit.TenantB} {
			if _, err := e.exec(ctx, tid, `INSERT INTO clientes (id, tenant_id, tipo_documento, numero_documento, condicion_sunat, nombre) VALUES (gen_random_uuid(), '{T}', `+fila+`, 'X')`); err != nil {
				t.Fatal(i, err)
			}
		}
	}
	if _, err := proveedor(t, e.bd.Owner).Up(ctx); err != nil {
		t.Fatal(err)
	}
	for _, tid := range []uuid.UUID{testkit.TenantA, testkit.TenantB} {
		var pendientes string
		if err := e.enTenant(ctx, tid, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, "SELECT string_agg(numero_documento, ',') FROM clientes WHERE condicion_consultar_en IS NOT NULL").Scan(&pendientes)
		}); err != nil || pendientes != rucA {
			t.Errorf("%s: %q %v", tid, pendientes, err)
		}
	}
	var forzada bool
	if err := e.app.QueryRow(ctx, "SELECT relrowsecurity AND relforcerowsecurity FROM pg_class WHERE oid = 'clientes'::regclass").Scan(&forzada); err != nil || !forzada {
		t.Fatal("RLS sin forzar", err)
	}
}

// Kit de seguridad de 02 T5 en el registro manual (CLI-NF4).
func TestCondicion_Seguridad(t *testing.T) {
	a := nuevaAPI(t)
	id := a.crearOK(t, testkit.TenantA, doc("6", rucA))
	authkit.Suite{
		IdP:        a.idp,
		Llamar:     authkit.LlamadaHTTP(a.h, http.MethodPut, httpapi.Prefijo+"/clientes/"+id+"/condicion-sunat"),
		Valido:     a.idp.Usuario(testkit.TenantA, "empresa-owner"),
		SinPermiso: a.idp.Usuario(testkit.TenantA, "vendedor"),
		TenantCruzado: func(t *testing.T, token string) {
			a.llamar(t, http.MethodPut, "/clientes/"+id+"/condicion-sunat", token, js(obj{"condicionSunat": "HABIDO"}), "If-Match", `"1"`).estado(http.StatusNotFound)
		},
	}.Ejecutar(t)
}

// CLI-NF3: el RUC no sale ni en los logs ni en las trazas, con el proveedor
// bien, caído o lento. No es paralela: cambia el logger y el trazador globales.
func TestCondicion_SinDatosEnLogsNiTrazas(t *testing.T) {
	a := levantarAPI(t)
	var buf bytes.Buffer
	var mu sync.Mutex
	previo, trazador := slog.Default(), otel.GetTracerProvider()
	tramos := tracetest.NewSpanRecorder()
	slog.SetDefault(obs.NewJSONLogger(escritor{&mu, &buf}, slog.LevelDebug))
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(tramos)))
	t.Cleanup(func() { slog.SetDefault(previo); otel.SetTracerProvider(trazador) })
	p := conProveedor(t, a)
	tA := testkit.TenantA
	bien, lento := simulador.RUC(9, "77"), simulador.RUC(9, "99")
	a.contribuyente(t, tA, bien).estado(200)
	a.contribuyente(t, tA, lento).estado(503)
	a.crearOK(t, tA, doc("6", lento))
	p.ciclo(t)
	p.caido.Store(true)
	a.contribuyente(t, tA, simulador.RUC(9, "03")).estado(503)

	mu.Lock()
	salida := buf.String()
	mu.Unlock()
	if !strings.Contains(salida, "consulta de RUC fallida") || !strings.Contains(salida, "condición SUNAT consultada") {
		t.Fatalf("faltan logs:\n%s", salida)
	}
	externas := 0
	for _, s := range tramos.Ended() {
		if s.Name() == "consulta.ruc" {
			externas++
		}
		salida += fmt.Sprintln(s.Name(), s.Attributes(), s.Events(), s.Status())
	}
	if externas != 4 {
		t.Errorf("%d tramos de consulta externa", externas)
	}
	for _, ruc := range []string{bien, lento, simulador.RUC(9, "03"), "EMPRESA SIMULADA"} {
		if i := strings.Index(salida, ruc); i >= 0 {
			t.Errorf("%q en logs o trazas: …%s…", ruc, salida[max(0, i-200):min(len(salida), i+60)])
		}
	}
}
