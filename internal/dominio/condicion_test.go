package dominio

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

var t0 = time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC)

func TestCondicionDelPadron(t *testing.T) {
	for s, want := range map[string]CondicionSunat{
		"HABIDO": Habido, " habido ": Habido, "NO HABIDO": NoHabido, "NO_HABIDO": NoHabido, "No  Habido": NoHabido,
		"NO HALLADO": Desconocido, "NO HALLADO SE MUDO DE DOMICILIO": Desconocido, "PENDIENTE": Desconocido, "": Desconocido,
	} {
		if got := CondicionDelPadron(s); got != want {
			t.Errorf("%q: %s, se esperaba %s", s, got, want)
		}
	}
}

func TestNuevoContribuyente(t *testing.T) {
	x, ok := NuevoContribuyente(ruc, " ACME  S.A.C.\n", "AV. UNO 1 ", "150101", "HABIDO", "activo", t0)
	if !ok || x.RazonSocial != "ACME S.A.C." || *x.Direccion != "AV. UNO 1" || *x.Ubigeo != "150101" || *x.Estado != "ACTIVO" || x.Condicion != Habido {
		t.Fatalf("%+v", x)
	}
	x, ok = NuevoContribuyente(ruc, "ACME", " - ", "-", "", "", t0)
	if !ok || x.Direccion != nil || x.Ubigeo != nil || x.Estado != nil {
		t.Fatalf("%+v", x)
	}
	if x, _ = NuevoContribuyente(ruc, strings.Repeat("ñ", 600), "", "", "", "", t0); len([]rune(x.RazonSocial)) != maxNombre {
		t.Fatal(len(x.RazonSocial))
	}
	if _, ok = NuevoContribuyente(ruc, " ", "", "", "HABIDO", "", t0); ok {
		t.Fatal("aceptó un contribuyente sin nombre")
	}
}

func TestIniciarCondicion(t *testing.T) {
	c := NuevoCliente(uuid.New(), datos("6", ruc)).IniciarCondicion(nil, t0)
	if c.Condicion.Condicion != Desconocido || c.Consulta.En == nil || !c.Consulta.En.Equal(t0) {
		t.Fatalf("%+v", c)
	}
	x := Contribuyente{Condicion: NoHabido, Estado: new("ACTIVO"), ConsultadoEn: t0}
	c = NuevoCliente(uuid.New(), datos("6", ruc)).IniciarCondicion(&x, t0.Add(time.Hour))
	if c.Condicion.Condicion != NoHabido || !c.Condicion.ConsultadaEn.Equal(t0) || *c.Condicion.Fuente != FuenteAPI || c.Consulta.En != nil || c.Version != 1 {
		t.Fatalf("%+v", c)
	}
	if c = NuevoCliente(uuid.New(), datos("1", "12345678")).IniciarCondicion(&x, t0); c.Condicion.Condicion != NoAplica || c.Consulta.En != nil {
		t.Fatalf("%+v", c)
	}
}

// R394: solo un cambio de condición o de estado sube la versión.
func TestConCondicion(t *testing.T) {
	c := NuevoCliente(uuid.New(), datos("6", ruc)).IniciarCondicion(nil, t0)
	d := func(cond CondicionSunat, estado *string, en time.Time) DatosCondicion {
		return DatosCondicion{Condicion: cond, Estado: estado, ConsultadaEn: &en, Fuente: new(FuenteAPI)}
	}
	for i, x := range []struct {
		d       DatosCondicion
		cambio  bool
		version int
	}{
		{d(Habido, new("ACTIVO"), t0), true, 2},
		{d(Habido, new("ACTIVO"), t0.Add(time.Hour)), false, 2},
		{d(Habido, new("BAJA"), t0), true, 3},
		{d(Habido, nil, t0), true, 4},
		{d(NoHabido, nil, t0), true, 5},
	} {
		var cambio bool
		var err error
		if c, cambio, err = c.ConCondicion(x.d); err != nil || cambio != x.cambio || c.Version != x.version || c.Condicion != x.d || c.Consulta.En != nil {
			t.Fatalf("%d: %+v cambio=%v %v", i, c, cambio, err)
		}
	}
	dni := NuevoCliente(uuid.New(), datos("1", "12345678"))
	if _, _, err := dni.ConCondicion(d(Habido, nil, t0)); !errors.Is(err, ErrNoEsRUC) {
		t.Fatal(err)
	}
	if _, err := NuevoClientesVarios(uuid.New()).PedirConsulta(t0); !errors.Is(err, ErrNoEsRUC) {
		t.Fatal(err)
	}
}

// Backoff: 1 min, 2, 4… con tope de 6 h; la condición conocida se conserva (R395).
func TestConsultaFallida(t *testing.T) {
	c := NuevoCliente(uuid.New(), datos("6", ruc)).IniciarCondicion(nil, t0)
	c.Condicion = DatosCondicion{Condicion: NoHabido}
	want := []time.Duration{1, 2, 4, 8, 16, 32, 64, 128, 256, 360, 360, 360}
	for i, m := range want {
		c = c.ConsultaFallida(t0)
		if got := c.Consulta.En.Sub(t0); got != m*time.Minute || c.Consulta.Intentos != i+1 {
			t.Errorf("intento %d: %s", i+1, got)
		}
	}
	c.Consulta.Intentos = 1 << 20
	if c = c.ConsultaFallida(t0); c.Consulta.En.Sub(t0) != esperaMaxima || c.Condicion.Condicion != NoHabido || c.Version != 1 {
		t.Fatalf("%+v", c)
	}
	if c, _ = c.PedirConsulta(t0); c.Consulta.Intentos != 0 || !c.Consulta.En.Equal(t0) {
		t.Fatalf("%+v", c.Consulta)
	}
}

func TestCondicionManual(t *testing.T) {
	d, err := CondicionManual("NO_HABIDO", new(" activo "), t0)
	if err != nil || d.Condicion != NoHabido || *d.Estado != "ACTIVO" || *d.Fuente != FuenteManual || !d.ConsultadaEn.Equal(t0) {
		t.Fatalf("%+v %v", d, err)
	}
	if d, err = CondicionManual("DESCONOCIDO", new(" "), t0); err != nil || d.Estado != nil {
		t.Fatalf("%+v %v", d, err)
	}
	for _, x := range []struct{ cond, estado, campo string }{
		{"NO_APLICA", "", "condicionSunat"}, {"habido", "", "condicionSunat"}, {"", "", "condicionSunat"},
		{"HABIDO", strings.Repeat("a", 51), "estadoContribuyente"}, {"HABIDO", "a\x00b", "estadoContribuyente"},
	} {
		var v *ErrValidacion
		if _, err := CondicionManual(x.cond, &x.estado, t0); !errors.As(err, &v) || len(v.Campos) != 1 || v.Campos[x.campo] == nil {
			t.Errorf("%+v: %v", x, err)
		}
	}
}

func TestValidarRUC(t *testing.T) {
	if err := ValidarRUC(ruc); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"", "2013131295", "20131312954", "2013131295X", "99131312955"} {
		var v *ErrValidacion
		if err := ValidarRUC(s); !errors.As(err, &v) || v.Campos["ruc"] == nil {
			t.Errorf("%q: %v", s, err)
		}
	}
}
