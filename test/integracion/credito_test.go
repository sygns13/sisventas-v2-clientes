// Crédito (05-clientes T5, H-CLI-02): PUT …/credito por HTTP y proyección de
// SaldoClienteActualizado con el consumidor real y un productor falso de Caja
// (hasta que exista 10). Lo que publica se valida contra el contrato.
package integracion_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/nats-io/nats.go/jetstream"

	authkit "github.com/sygns13/sisventas-v2-libs-go/auth/testkit"
	"github.com/sygns13/sisventas-v2-libs-go/eventos"
	"github.com/sygns13/sisventas-v2-libs-go/tenant"
	"github.com/sygns13/sisventas-v2-libs-go/testkit"

	httpapi "github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/http"
	natsapi "github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/nats"
	"github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-clientes/internal/contratos"
	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
)

func (a *api) credito(t *testing.T, tid uuid.UUID, rol, id string, version int, linea string, bloqueado bool) resp {
	return a.llamar(t, http.MethodPut, "/clientes/"+id+"/credito", a.token(tid, rol),
		js(obj{"lineaCredito": linea, "creditoBloqueado": bloqueado}), "If-Match", fmt.Sprintf("%q", fmt.Sprint(version)))
}

// cr: credito del contrato, para comparar.
func cr(linea, usado, disponible string, manual bool, motivo any) string {
	return js(obj{"linea": linea, "usado": usado, "disponible": disponible, "bloqueado": motivo != nil, "bloqueoManual": manual, "motivoBloqueo": motivo})
}

// H-CLI-02: asignar, bloquear y desbloquear, con auditoría y evento por cambio.
func TestCredito_Asignar(t *testing.T) {
	a := nuevaAPI(t)
	tA, tB := testkit.TenantA, testkit.TenantB
	id := a.crearOK(t, tA, doc("6", rucA))

	r := a.credito(t, tA, "empresa-owner", id, 1, "1500.5", false).estado(200)
	if m := r.json(); js(m["credito"]) != cr("1500.50", "0", "1500.50", false, nil) || r.Header().Get("ETag") != `"2"` || m["version"] != 2.0 {
		t.Fatalf("%v", m)
	}
	if m := a.credito(t, tA, "empresa-admin", id, 2, "1500.50", true).estado(200).json(); js(m["credito"]) != cr("1500.50", "0", "0", true, "BLOQUEO_MANUAL") {
		t.Fatalf("%v", m)
	}
	// Sin cambio: 200 con la misma versión (R386). Versión vieja: 412.
	if r = a.credito(t, tA, "empresa-admin", id, 3, "1500.5", true).estado(200); r.Header().Get("ETag") != `"3"` {
		t.Fatal(r.Header())
	}
	a.credito(t, tA, "empresa-admin", id, 2, "9", false).estado(http.StatusPreconditionFailed)
	// Ni otro rol, ni otra empresa, ni un monto inválido.
	a.credito(t, tA, "vendedor", id, 3, "9", false).estado(http.StatusForbidden)
	a.credito(t, tA, "cajero", id, 3, "9", false).estado(http.StatusForbidden)
	a.credito(t, tB, "empresa-owner", id, 3, "9", false).estado(http.StatusNotFound)
	a.credito(t, tA, "empresa-owner", id, 3, "-1", false).errores("lineaCredito")
	// Línea 0 = solo contado, también en un cliente inactivo (R387).
	a.accion(t, tA, id, "desactivar").estado(204)
	if m := a.credito(t, tA, "empresa-owner", id, 4, "0", false).estado(200).json(); js(m["credito"]) != cr("0", "0", "0", false, "SIN_LINEA") || m["activo"] != false {
		t.Fatalf("%v", m)
	}

	evs := a.eventos(t) // alta, 2 de crédito, desactivar, crédito
	if len(evs) != 5 {
		t.Fatalf("%d eventos", len(evs))
	}
	for i, e := range evs {
		if e.version != i+1 || e.tenant != tA || i > 0 && e.tipo != aplicacion.TipoClienteActualizado {
			t.Errorf("evento %d: %s v%d", i, e.tipo, e.version)
		}
	}
	if js(evs[2].data["credito"]) != cr("1500.50", "0", "0", true, "BLOQUEO_MANUAL") {
		t.Errorf("%v", evs[2].data)
	}

	// Auditoría: quién, antes y después; solo los cambios, y solo la ve su empresa.
	var filas string
	auditoria := `SELECT coalesce(jsonb_agg(jsonb_build_array(actor, accion, antes, despues) ORDER BY creado_en, id), '[]')::text FROM auditoria_credito WHERE cliente_id = $1`
	a.consultar(t, tA, auditoria, []any{id}, &filas)
	estado := func(linea string, bloqueado bool) obj {
		return obj{"lineaCredito": linea, "creditoBloqueado": bloqueado}
	}
	fila := func(antes, despues obj) []any { return []any{"sub-a", "MODIFICAR_CREDITO", antes, despues} }
	var got any
	if err := json.Unmarshal([]byte(filas), &got); err != nil {
		t.Fatal(err)
	}
	if want := js([]any{
		fila(estado("0", false), estado("1500.50", false)), fila(estado("1500.50", false), estado("1500.50", true)),
		fila(estado("1500.50", true), estado("0", false)),
	}); js(got) != want {
		t.Errorf("auditoría\n%s\nse esperaba\n%s", js(got), want)
	}
	if a.consultar(t, tB, auditoria, []any{id}, &filas); filas != "[]" {
		t.Errorf("B ve la auditoría de A: %s", filas)
	}
}

// MIENTRAS sea NO_HABIDO el crédito está bloqueado, sin importar la línea.
func TestCredito_NoHabido(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	id := a.crearOK(t, tA, doc("6", rucA))
	a.sembrarSQL(t, tA, `UPDATE clientes SET condicion_sunat = 'NO_HABIDO' WHERE id = $1`, id) // la registra T6
	for i, x := range []struct {
		linea  string
		manual bool
	}{{"5000.00", false}, {"9000.00", true}, {"9000.00", false}} {
		if m := a.credito(t, tA, "empresa-owner", id, i+1, x.linea, x.manual).estado(200).json(); js(m["credito"]) != cr(x.linea, "0", "0", x.manual, "NO_HABIDO") {
			t.Fatalf("%v", m)
		}
	}
	a.sembrarSQL(t, tA, `UPDATE clientes SET condicion_sunat = 'HABIDO' WHERE id = $1`, id)
	if m := a.credito(t, tA, "empresa-owner", id, 4, "9000", false).estado(200).json(); js(m["credito"]) != cr("9000.00", "0", "9000.00", false, nil) {
		t.Fatalf("%v", m)
	}
}

// caja: productor falso de SaldoClienteActualizado.
type caja struct {
	t   *testing.T
	js  jetstream.JetStream
	val *contratos.Validador
}

func eventoSaldo(tid uuid.UUID, cliente string, version int64, saldo string) eventos.Event {
	cid := uuid.MustParse(cliente)
	e, err := eventos.Nuevo(natsapi.TipoSaldoClienteActualizado, cid, version, obj{
		"clienteId": cid, "saldoPorCobrar": saldo, "ventasConSaldo": 1, "incluyeVentas": []uuid.UUID{uuid.Must(uuid.NewV7())}, "version": version,
	})
	if err != nil {
		panic(err)
	}
	e.ID, e.Source, e.Time, e.TenantID = uuid.Must(uuid.NewV7()), "/sisventas/caja", time.Now().UTC(), tid
	e.CorrelationID, e.TraceParent = e.ID, "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	return e
}

// manejar llama al handler como lo hace eventos.Consume: transacción y
// contexto con el tenant del evento.
func (a *api) manejar(t *testing.T, h eventos.Handler, e eventos.Event) error {
	return a.enTenant(t.Context(), e.TenantID, func(tx pgx.Tx) error { return h(tenant.With(t.Context(), e.TenantID), tx, e) })
}

// publicar valida contra el contrato, salvo los que deben ser inválidos.
func (c caja) publicar(e eventos.Event, valido bool) uuid.UUID {
	c.t.Helper()
	b, err := json.Marshal(e)
	if err != nil {
		c.t.Fatal(err)
	}
	if err := c.val.Validar(e.Type, b); (err == nil) != valido {
		c.t.Fatalf("contrato del productor falso: %v", err)
	}
	subj, err := eventos.SubjectNATS(e.Type)
	if err != nil {
		c.t.Fatal(err)
	}
	if _, err := c.js.Publish(c.t.Context(), subj, b); err != nil { // sin Nats-Msg-Id: que deduplique la inbox
		c.t.Fatal(err)
	}
	return e.ID
}

// H-CLI-02: orden, idempotencia, aislamiento y DLQ con NATS.
func TestCredito_SaldoDeCaja(t *testing.T) {
	a := nuevaAPI(t)
	nats := testkit.NATS(t)
	_, jsPub := nats.Conectar(t)
	_, jsCons := nats.Conectar(t)
	testkit.CrearStreams(t, jsPub, "caja")
	val, err := contratos.NuevoValidador("../../contratos/eventos")
	if err != nil {
		t.Fatal(err)
	}
	c := caja{t, jsPub, val}
	tA, tB := testkit.TenantA, testkit.TenantB
	id, idB := a.crearOK(t, tA, doc("6", rucA)), a.crearOK(t, tB, doc("6", rucA))
	a.credito(t, tA, "empresa-owner", id, 1, "1500", false).estado(200) // v2

	ctx, cancel := context.WithCancel(t.Context())
	fin := make(chan error, 1)
	go func() { fin <- natsapi.ConsumirCaja(ctx, jsCons, a.app) }()
	t.Cleanup(func() {
		cancel()
		if err := <-fin; err != nil {
			t.Errorf("consumidor: %v", err)
		}
	})
	procesado := func(tid, ev uuid.UUID) (hay bool) {
		a.consultar(t, tid, `SELECT EXISTS (SELECT 1 FROM inbox WHERE consumidor = $1 AND event_id = $2)`, []any{natsapi.DurableCaja, ev}, &hay)
		return hay
	}
	esperar := func(tid, ev uuid.UUID) {
		t.Helper()
		for lim := time.Now().Add(20 * time.Second); !procesado(tid, ev); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(lim) {
				t.Fatalf("evento %s sin procesar", ev)
			}
		}
	}
	saldo := func(tid uuid.UUID, id string) string {
		var usado string
		var vCaja int64
		var v int
		a.consultar(t, tid, "SELECT credito_usado::text, credito_usado_version, version FROM clientes WHERE id = $1", []any{id}, &usado, &vCaja, &v)
		return fmt.Sprintf("%s caja=%d v%d", usado, vCaja, v)
	}
	comprobar := func(paso, tid uuid.UUID, id, want string) {
		t.Helper()
		esperar(tid, paso)
		if s := saldo(tid, id); s != want {
			t.Fatalf("%s, se esperaba %s", s, want)
		}
	}

	e2 := eventoSaldo(tA, id, 2, "320.5")
	comprobar(c.publicar(e2, true), tA, id, "320.50 caja=2 v3")
	comprobar(c.publicar(eventoSaldo(tA, id, 1, "900"), true), tA, id, "320.50 caja=2 v3") // desordenado: no retrocede
	c.publicar(e2, true)                                                                   // el mismo evento otra vez
	comprobar(c.publicar(eventoSaldo(tA, id, 2, "777"), true), tA, id, "320.50 caja=2 v3") // otro evento, misma versión
	comprobar(c.publicar(eventoSaldo(tA, id, 5, "320.50"), true), tA, id, "320.50 caja=5 v3")
	comprobar(c.publicar(eventoSaldo(tA, id, 4, "100"), true), tA, id, "320.50 caja=5 v3")
	comprobar(c.publicar(eventoSaldo(tA, id, 6, "2000"), true), tA, id, "2000.00 caja=6 v4") // más que la línea
	comprobar(c.publicar(eventoSaldo(tB, idB, 1, "50"), true), tB, idB, "50.00 caja=1 v2")
	comprobar(c.publicar(eventoSaldo(tA, id, 7, "0"), true), tA, id, "0.00 caja=7 v5")

	// Un ClienteActualizado por cambio de lo usado, con lo derivado.
	var creditos []string
	for _, e := range a.eventos(t) {
		if e.agregado == id && e.version > 2 {
			creditos = append(creditos, js(e.data["credito"]))
		}
	}
	if want := []string{
		cr("1500.00", "320.50", "1179.50", false, nil), cr("1500.00", "2000.00", "0", false, nil), cr("1500.00", "0", "1500.00", false, nil),
	}; strings.Join(creditos, "\n") != strings.Join(want, "\n") {
		t.Errorf("eventos\n%s", strings.Join(creditos, "\n"))
	}
	// La proyección no es del usuario: ni auditoría ni actualizado_por.
	var actor string
	var n int
	a.consultar(t, tA, "SELECT actualizado_por, (SELECT count(*) FROM auditoria_credito) FROM clientes WHERE id = $1", []any{id}, &actor, &n)
	if actor != "sub-a" || n != 1 {
		t.Errorf("actualizado por %q, %d auditorías", actor, n)
	}
	// El If-Match leído antes del saldo ya no sirve (R375).
	a.credito(t, tA, "empresa-owner", id, 2, "10", false).estado(http.StatusPreconditionFailed)

	// "Clientes varios" también proyecta su saldo y sigue sin crédito (R388).
	if err := a.manejar(t, natsapi.EmpresaRegistrada, eventos.Event{Type: natsapi.TipoEmpresaRegistrada, TenantID: tA}); err != nil {
		t.Fatal(err)
	}
	var varios string
	a.consultar(t, tA, "SELECT id::text FROM clientes WHERE es_clientes_varios", nil, &varios)
	a.credito(t, tA, "empresa-owner", varios, 1, "10", false).estado(http.StatusUnprocessableEntity)
	comprobar(c.publicar(eventoSaldo(tA, varios, 1, "15"), true), tA, varios, "15.00 caja=1 v2")

	// A la DLQ sin reintentos (R384): cliente inexistente, de otra empresa, saldo negativo, sobre y data distintos.
	mal := []eventos.Event{
		eventoSaldo(tA, uuid.NewString(), 1, "10"), eventoSaldo(tB, id, 9, "10"), eventoSaldo(tA, id, 9, "-5"), eventoSaldo(tA, id, 9, "10"),
	}
	mal[3].AggregateVersion = 10
	for i, e := range mal {
		c.publicar(e, i != 2)
	}
	dlq, err := jsPub.OrderedConsumer(t.Context(), "DLQ", jetstream.OrderedConsumerConfig{FilterSubjects: []string{eventos.SubjectDLQ(natsapi.DurableCaja)}})
	if err != nil {
		t.Fatal(err)
	}
	for i, e := range mal {
		msg, err := dlq.Next(jetstream.FetchMaxWait(20 * time.Second))
		if err != nil {
			t.Fatalf("DLQ %d: %v", i, err)
		}
		var x eventos.Event
		if err := json.Unmarshal(msg.Data(), &x); err != nil || x.ID != e.ID || msg.Headers().Get(eventos.CabeceraDLQEntregas) != "1" {
			t.Errorf("DLQ %d: %s, entregas %s, %v", i, x.ID, msg.Headers().Get(eventos.CabeceraDLQEntregas), err)
		}
		if procesado(e.TenantID, e.ID) {
			t.Errorf("DLQ %d: quedó en la inbox", i)
		}
	}
	if s := saldo(tA, id); s != "0.00 caja=7 v5" {
		t.Fatal(s)
	}
}

// Payload que el consumidor no puede aplicar: error, sin tocar al cliente.
func TestSaldoClienteActualizado_Invalido(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	id := a.crearOK(t, tA, doc("1", "12345678"))
	otroTipo := eventoSaldo(tA, id, 1, "10")
	otroTipo.Type = "pe.sisventas.caja.CobroRegistrado.v1"
	malTipo := eventoSaldo(tA, id, 1, "10")
	malTipo.Data = json.RawMessage(`{"clienteId":"` + id + `","saldoPorCobrar":10,"version":1}`)
	sinVersion := eventoSaldo(tA, id, 1, "10")
	sinVersion.Data = json.RawMessage(`{"clienteId":"` + id + `","saldoPorCobrar":"10"}`)
	for i, e := range []eventos.Event{otroTipo, malTipo, sinVersion} {
		if err := a.manejar(t, natsapi.SaldoClienteActualizado, e); err == nil {
			t.Errorf("caso %d aceptado", i)
		}
	}
	noEsta := eventoSaldo(tA, uuid.NewString(), 1, "10")
	if err := a.manejar(t, natsapi.SaldoClienteActualizado, noEsta); !errors.Is(err, dominio.ErrNoEncontrado) {
		t.Error(err)
	}
	if a.version(t, tA, id) != 1 || len(a.eventos(t)) != 1 {
		t.Error("un evento inválido escribió")
	}
}

// Carrera: n saldos en cualquier orden y n cambios de línea a la vez. No se
// pierde ninguno y cada versión del cliente se publica una sola vez.
func TestCredito_Concurrencia(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	id := a.crearOK(t, tA, doc("6", rucA))
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Go(func() {
			e := eventoSaldo(tA, id, int64(i+1), fmt.Sprint(100+i))
			errs[i] = a.manejar(t, natsapi.SaldoClienteActualizado, e)
		})
	}
	// Todos parten de la versión 1: gana uno como mucho; el resto, 412.
	c, _ := enParalelo(func(i int) resp { return a.credito(t, tA, "empresa-owner", id, 1, fmt.Sprint(1000+i), false) })
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	if c[200] > 1 || c[200]+c[412] != n {
		t.Errorf("If-Match: %v", c)
	}
	m := a.credito(t, tA, "empresa-owner", id, a.version(t, tA, id), "5000", false).estado(200).json()
	if js(m["credito"]) != cr("5000.00", fmt.Sprintf("%d.00", 100+n-1), fmt.Sprintf("%d.00", 4900-n+1), false, nil) {
		t.Errorf("%v", m["credito"])
	}
	vistas := map[int]bool{}
	evs := a.eventos(t)
	for _, e := range evs {
		vistas[e.version] = true
	}
	if v := a.version(t, tA, id); len(vistas) != v || len(evs) != v {
		t.Errorf("versión %d, %d eventos, %d versiones distintas", v, len(evs), len(vistas))
	}
	var auditadas int
	a.consultar(t, tA, "SELECT count(*) FROM auditoria_credito", nil, &auditadas)
	if auditadas != c[200]+1 {
		t.Errorf("%d auditorías, %d cambios", auditadas, c[200]+1)
	}
}

// Kit de seguridad de 02 T5 (CLI-NF4): aquí el vendedor no tiene permiso.
func TestCredito_Seguridad(t *testing.T) {
	a := nuevaAPI(t)
	id := a.crearOK(t, testkit.TenantA, doc("6", rucA))
	authkit.Suite{
		IdP:        a.idp,
		Llamar:     authkit.LlamadaHTTP(a.h, http.MethodPut, httpapi.Prefijo+"/clientes/"+id+"/credito"),
		Valido:     a.idp.Usuario(testkit.TenantA, "empresa-admin"),
		SinPermiso: a.idp.Usuario(testkit.TenantA, "vendedor"),
		TenantCruzado: func(t *testing.T, token string) {
			a.llamar(t, http.MethodPut, "/clientes/"+id+"/credito", token, `{"lineaCredito":"1","creditoBloqueado":false}`, "If-Match", `"1"`).estado(http.StatusNotFound)
		},
	}.Ejecutar(t)
}
