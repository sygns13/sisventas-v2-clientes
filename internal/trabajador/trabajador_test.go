package trabajador

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"
)

type casos struct {
	hora                 time.Duration
	programar, procesar  int
	errProgramar, errPro error
}

func (c *casos) ProgramarCicloDiario(_ context.Context, h time.Duration) (int, error) {
	c.hora, c.programar = h, c.programar+1
	return 1, c.errProgramar
}

func (c *casos) ProcesarConsultas(context.Context) (aplicacion.ReporteConsultas, error) {
	c.procesar++
	return aplicacion.ReporteConsultas{Consultadas: 1}, c.errPro
}

func libre(ctx context.Context, fn func(context.Context) error) (bool, error) { return true, fn(ctx) }

func TestCiclo(t *testing.T) {
	c := &casos{errProgramar: errors.New("bd")}
	tr, err := Nuevo(c, libre, Config{Cada: time.Second, Hora: "03:30"})
	if err != nil {
		t.Fatal(err)
	}
	// Aunque falle el ciclo diario, atiende las pendientes.
	if err := tr.Ciclo(t.Context()); err != nil || c.hora != 3*time.Hour+30*time.Minute || c.procesar != 1 {
		t.Fatalf("%+v %v", c, err)
	}
	c.errPro = errors.New("bd")
	if err := tr.Ciclo(t.Context()); !errors.Is(err, c.errPro) {
		t.Fatal(err)
	}
	// Otra réplica tiene el bloqueo: no hace nada.
	tr.bloqueo = func(context.Context, func(context.Context) error) (bool, error) { return false, nil }
	if err := tr.Ciclo(t.Context()); err != nil || c.procesar != 2 {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestEjecutar_SigueTrasUnError(t *testing.T) {
	c := &casos{errPro: errors.New("bd")}
	tr, _ := Nuevo(c, libre, Config{Cada: time.Millisecond, Hora: "00:00"})
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := tr.Ejecutar(ctx); err != nil || c.procesar < 2 {
		t.Fatalf("%d ciclos, %v", c.procesar, err)
	}
}

func TestNuevo_Config(t *testing.T) {
	for _, cfg := range []Config{{Cada: time.Second, Hora: "25:00"}, {Cada: time.Second, Hora: "3am"}, {Cada: 0, Hora: "03:00"}} {
		if _, err := Nuevo(&casos{}, libre, cfg); err == nil {
			t.Errorf("%+v aceptada", cfg)
		}
	}
}
