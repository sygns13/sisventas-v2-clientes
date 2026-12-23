package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
	"github.com/sygns13/sisventas-v2-libs-go/auth/sesion"

	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
)

func TestSnapshots(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	casos := map[string]struct {
		args      []string
		errSesion error
		n         int
		err       error
		codigo    int
		sesion    bool        // pide sesión
		pedidos   []uuid.UUID // nil = todos
		solicita  bool
		texto     string
	}{
		"todos":               {n: 7, sesion: true, solicita: true, texto: "eventos encolados: 7"},
		"dos tenants":         {args: []string{"-tenant", a.String(), "--tenant", b.String()}, n: 2, sesion: true, solicita: true, pedidos: []uuid.UUID{a, b}, texto: "encolados: 2"},
		"no es plataforma":    {errSesion: sesion.ErrNoPlataforma, sesion: true, codigo: 1, texto: "platform-admin"},
		"tenant desconocido":  {args: []string{"-tenant", a.String()}, err: fmt.Errorf("tenant: %w", dominio.ErrNoEncontrado), sesion: true, solicita: true, pedidos: []uuid.UUID{a}, codigo: 3, texto: "no se encoló ninguno"},
		"falla a medias":      {n: 3, err: errors.New("bd caída"), sesion: true, solicita: true, codigo: 1, texto: "antes del error: 3"},
		"uuid inválido":       {args: []string{"-tenant", "x"}, codigo: 1, texto: "invalid value"},
		"argumentos de más":   {args: []string{"solicitar"}, codigo: 1, texto: "uso: clientes snapshots"},
		"bandera desconocida": {args: []string{"-todos"}, codigo: 1, texto: "not defined"},
	}
	for nombre, c := range casos {
		t.Run(nombre, func(t *testing.T) {
			var sesiones, solicitudes int
			var pedidos []uuid.UUID
			var salida bytes.Buffer
			codigo := snapshots(t.Context(), c.args, &salida, &salida, entornoSnapshots{
				autenticar: func(context.Context, io.Writer) (auth.Principal, error) {
					sesiones++
					return auth.Principal{Sub: "plat-1"}, c.errSesion
				},
				solicitar: func(_ context.Context, ts []uuid.UUID) (int, error) {
					solicitudes++
					pedidos = ts
					return c.n, c.err
				},
			})
			if codigo != c.codigo || !strings.Contains(salida.String(), c.texto) {
				t.Fatalf("código %d (quiero %d):\n%s", codigo, c.codigo, salida.String())
			}
			if (sesiones == 1) != c.sesion || (solicitudes == 1) != c.solicita || !slices.Equal(pedidos, c.pedidos) {
				t.Fatalf("sesiones %d, solicitudes %d, tenants %v", sesiones, solicitudes, pedidos)
			}
		})
	}
}
