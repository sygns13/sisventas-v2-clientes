package dominio_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
)

func TestNuevoPing(t *testing.T) {
	ahora := time.Date(2026, 12, 10, 15, 0, 0, 0, time.FixedZone("PE", -5*3600))
	casos := []struct {
		nombre  string
		mensaje string
		err     error
	}{
		{"válido", "hola", nil},
		{"200 caracteres multibyte", strings.Repeat("ñ", dominio.MaxMensaje), nil},
		{"vacío", "", dominio.ErrMensajeInvalido},
		{"solo espacios", "   ", dominio.ErrMensajeInvalido},
		{"201 caracteres", strings.Repeat("a", dominio.MaxMensaje+1), dominio.ErrMensajeInvalido},
		{"UTF-8 inválido", "\xff", dominio.ErrMensajeInvalido},
	}
	for _, c := range casos {
		t.Run(c.nombre, func(t *testing.T) {
			p, err := dominio.NuevoPing(c.mensaje, ahora)
			if !errors.Is(err, c.err) {
				t.Fatalf("err = %v, se esperaba %v", err, c.err)
			}
			if err != nil {
				return
			}
			if p.ID.Version() != 7 {
				t.Errorf("id versión %d, se esperaba UUIDv7", p.ID.Version())
			}
			if p.RegistradoEn.Location() != time.UTC || !p.RegistradoEn.Equal(ahora) {
				t.Errorf("RegistradoEn = %v, se esperaba %v en UTC", p.RegistradoEn, ahora)
			}
			ev := p.Registrado()
			if ev.PingID != p.ID || ev.Mensaje != p.Mensaje || !ev.RegistradoEn.Equal(p.RegistradoEn) {
				t.Errorf("evento %+v no corresponde al ping %+v", ev, p)
			}
		})
	}
}
