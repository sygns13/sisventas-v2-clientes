package aplicacion_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
)

func TestAsignarCredito(t *testing.T) {
	m := nueva()
	s := aplicacion.NuevoServicio(m)
	ctx := t.Context()
	c, _ := s.Crear(ctx, vendedor, datos("6", ruc))

	n, err := s.AsignarCredito(ctx, admin, c.ID, 1, 150000, true)
	if err != nil || n.Version != 2 || m.clientes[c.ID].Credito.Linea != 150000 || m.actor != "adm" {
		t.Fatalf("%+v %v", n, err)
	}
	want := aplicacion.Auditoria{
		Actor: "adm", Accion: aplicacion.AccionModificarCredito, ClienteID: c.ID,
		Antes:   aplicacion.CreditoAuditado{LineaCredito: "0"},
		Despues: aplicacion.CreditoAuditado{LineaCredito: "1500.00", CreditoBloqueado: true},
	}
	if len(m.audit) != 1 || m.audit[0] != want {
		t.Fatalf("%+v", m.audit)
	}
	if e := m.eventos[len(m.eventos)-1]; len(m.eventos) != 2 || e.Tipo != aplicacion.TipoClienteActualizado || e.Version != 2 {
		t.Fatalf("%+v", m.eventos)
	}

	// Sin cambio: el cliente igual, sin auditoría ni evento; la versión se revisa igual.
	if n, err = s.AsignarCredito(ctx, admin, c.ID, 2, 150000, true); err != nil || n.Version != 2 || n.ID != c.ID {
		t.Fatalf("%+v %v", n, err)
	}
	if _, err = s.AsignarCredito(ctx, admin, c.ID, 1, 150000, true); !errors.Is(err, dominio.ErrVersion) {
		t.Fatal(err)
	}
	if _, err = s.AsignarCredito(ctx, admin, uuid.New(), 1, 0, false); !errors.Is(err, dominio.ErrNoEncontrado) {
		t.Fatal(err)
	}
	v := dominio.NuevoClientesVarios(uuid.New())
	m.clientes[v.ID] = v
	if _, err = s.AsignarCredito(ctx, admin, v.ID, 9, 100, false); !errors.Is(err, dominio.ErrInmutable) {
		t.Fatal(err)
	}
	if len(m.audit) != 1 || len(m.eventos) != 2 {
		t.Fatalf("%d auditorías, %d eventos", len(m.audit), len(m.eventos))
	}

	falla := errors.New("bd")
	for _, donde := range []string{"escribir", "auditar"} {
		m.fallo = map[string]error{donde: falla}
		if _, err := s.AsignarCredito(ctx, admin, c.ID, m.clientes[c.ID].Version, 200, false); !errors.Is(err, falla) {
			t.Errorf("%s: %v", donde, err)
		}
	}
	if len(m.eventos) != 2 {
		t.Fatal("publicó sin guardar o sin auditar")
	}
}

func TestProyectarSaldo(t *testing.T) {
	m := nueva()
	s := aplicacion.NuevoServicio(m)
	ctx := t.Context()
	c, _ := s.Crear(ctx, vendedor, datos("6", ruc))
	for i, x := range []struct {
		importe  dominio.Dinero
		version  int64
		usado    dominio.Dinero
		cli, evs int
	}{
		{3000, 2, 3000, 2, 2},
		{1000, 1, 3000, 2, 2}, // desordenado
		{3000, 3, 3000, 2, 2}, // mismo importe
		{0, 4, 0, 3, 3},
	} {
		if err := aplicacion.ProyectarSaldo(ctx, m, aplicacion.Saldo{ClienteID: c.ID, Importe: x.importe, Version: x.version}); err != nil {
			t.Fatal(i, err)
		}
		if n := m.clientes[c.ID]; n.Credito.Usado != x.usado || n.Version != x.cli || len(m.eventos) != x.evs {
			t.Fatalf("%d: %+v, %d eventos", i, n, len(m.eventos))
		}
	}
	if m.clientes[c.ID].Credito.UsadoVersion != 4 || len(m.audit) != 0 {
		t.Fatalf("%+v", m.clientes[c.ID].Credito)
	}
	if err := aplicacion.ProyectarSaldo(ctx, m, aplicacion.Saldo{ClienteID: uuid.New(), Version: 1}); !errors.Is(err, dominio.ErrNoEncontrado) {
		t.Fatal(err)
	}
	m.fallo["escribir"] = errors.New("bd")
	if err := aplicacion.ProyectarSaldo(ctx, m, aplicacion.Saldo{ClienteID: c.ID, Importe: 9, Version: 9}); err == nil || len(m.eventos) != 3 {
		t.Fatal(err, len(m.eventos))
	}
}
