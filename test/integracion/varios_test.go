// "Clientes varios" (05-clientes T4, H-CLI-04): NATS → inbox → cliente
// genérico del tenant y ClienteRegistrado, con el consumidor real.
package integracion_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/sygns13/sisventas-v2-libs-go/eventos"
	"github.com/sygns13/sisventas-v2-libs-go/testkit"

	natsapi "github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/nats"
	"github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"
)

func TestClientesVarios(t *testing.T) {
	a := nuevaAPI(t)
	nats := testkit.NATS(t)
	_, jsPub := nats.Conectar(t)
	_, jsCons := nats.Conectar(t)
	testkit.CrearStreams(t, jsPub, "organizacion")

	tA, tB := testkit.TenantA, testkit.TenantB
	publicar := func(tid uuid.UUID, eventoID uuid.UUID, msgID string) {
		t.Helper()
		e, err := eventos.Nuevo(natsapi.TipoEmpresaRegistrada, tid, 1, obj{"id": tid, "ruc": rucA, "seriesIniciales": []any{}})
		if err != nil {
			t.Fatal(err)
		}
		e.ID, e.Source, e.Time, e.TenantID = eventoID, "/sisventas/organizacion", time.Now().UTC(), tid
		e.CorrelationID, e.TraceParent = e.ID, "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		subj, err := eventos.SubjectNATS(natsapi.TipoEmpresaRegistrada)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := jsPub.Publish(t.Context(), subj, b, jetstream.WithMsgID(msgID)); err != nil {
			t.Fatal(err)
		}
	}
	// esperar a que la inbox registre el evento.
	esperar := func(tid, id uuid.UUID) {
		t.Helper()
		for lim := time.Now().Add(20 * time.Second); time.Now().Before(lim); time.Sleep(20 * time.Millisecond) {
			var hay bool
			a.consultar(t, tid, `SELECT EXISTS (SELECT 1 FROM inbox WHERE consumidor = $1 AND event_id = $2)`,
				[]any{natsapi.DurableOrganizacion, id}, &hay)
			if hay {
				return
			}
		}
		t.Fatalf("evento %s sin procesar", id)
	}

	// Publicado antes de que exista el consumidor: no se pierde (R89).
	evA := uuid.Must(uuid.NewV7())
	publicar(tA, evA, "a1")
	ctx, cancel := context.WithCancel(t.Context())
	fin := make(chan error, 1)
	go func() { fin <- natsapi.ConsumirOrganizacion(ctx, jsCons, a.app) }()
	t.Cleanup(func() {
		cancel()
		if err := <-fin; err != nil {
			t.Errorf("consumidor: %v", err)
		}
	})
	esperar(tA, evA)

	// El mismo evento repetido y otro evento de la misma empresa: sigue siendo uno.
	publicar(tA, evA, "a2")
	evA2, evB := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	publicar(tA, evA2, "a3")
	publicar(tB, evB, "b1")
	esperar(tA, evA2)
	esperar(tB, evB)

	evs := a.eventos(t)
	if len(evs) != 2 || evs[0].tenant != tA || evs[1].tenant != tB {
		t.Fatalf("%d eventos", len(evs))
	}
	for _, e := range evs {
		d := e.data
		if e.tipo != aplicacion.TipoClienteRegistrado || e.version != 1 || d["tipoDocumento"] != "0" || d["numeroDocumento"] != "-" ||
			d["nombre"] != "Clientes varios" || d["esClientesVarios"] != true || d["condicionSunat"] != "NO_APLICA" || d["activo"] != true ||
			d["credito"].(obj)["linea"] != "0" {
			t.Errorf("%s", js(d))
		}
		var n int
		a.consultar(t, e.tenant, "SELECT count(*) FROM clientes WHERE es_clientes_varios", nil, &n)
		if n != 1 {
			t.Errorf("%d clientes varios en %s", n, e.tenant)
		}
	}

	// CLI-R4: no se edita ni se desactiva, tampoco el owner; activar no cambia nada.
	id := evs[0].agregado
	if m := a.modificarComo(t, tA, "empresa-owner", id, 1, doc("1", "12345678")).estado(http.StatusUnprocessableEntity).json(); m["title"] != "Cliente inmutable" {
		t.Errorf("%v", m)
	}
	a.accion(t, tA, id, "desactivar").estado(http.StatusUnprocessableEntity)
	a.accion(t, tA, id, "activar").estado(http.StatusNoContent)
	a.accion(t, tB, id, "desactivar").estado(http.StatusNotFound)
	if v := a.version(t, tA, id); v != 1 || len(a.eventos(t)) != 2 {
		t.Fatalf("versión %d, %d eventos", v, len(a.eventos(t)))
	}
}

// Un tipo que no es EmpresaRegistrada es un error permanente (a la DLQ).
func TestEmpresaRegistrada_TipoInesperado(t *testing.T) {
	a := nuevaAPI(t)
	err := a.enTenant(t.Context(), testkit.TenantA, func(tx pgx.Tx) error {
		return natsapi.EmpresaRegistrada(t.Context(), tx, eventos.Event{Type: "pe.sisventas.organizacion.Otro.v1", TenantID: testkit.TenantA})
	})
	if err == nil {
		t.Fatal("se esperaba un error")
	}
}
