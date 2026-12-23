package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
	"github.com/sygns13/sisventas-v2-libs-go/auth/sesion"
	"github.com/sygns13/sisventas-v2-libs-go/config"
	"github.com/sygns13/sisventas-v2-libs-go/datos"
	"github.com/sygns13/sisventas-v2-libs-go/obs"

	"github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/pg"
	"github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
)

// Códigos de salida de clientes snapshots (los de orgctl snapshots).
const (
	salidaOK       = 0
	salidaError    = 1
	salidaInvalido = 3
)

// ConfigSnapshots (prefijo SV, la del servicio).
type ConfigSnapshots struct {
	DSNApp string `env:"PG_DSN_APP" required:"true"` // rol clientes_app (RLS)
}

// entornoSnapshots: la sesión del operador y el caso de uso; las pruebas lo
// reemplazan.
type entornoSnapshots struct {
	autenticar func(ctx context.Context, out io.Writer) (auth.Principal, error)
	solicitar  func(ctx context.Context, tenants []uuid.UUID) (int, error)
}

func correrSnapshots(args []string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	shutdown, err := obs.Setup(ctx, nombre)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "error:", err)
		return salidaError
	}
	defer func() {
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = shutdown(sctx)
	}()
	return snapshots(ctx, args, os.Stdout, os.Stderr, entornoSnapshots{
		autenticar: sesion.DesdeEntorno, solicitar: solicitarSnapshots,
	})
}

// snapshots encola el ClientesSnapshot de los tenants pedidos (sin -tenant,
// todos). Exige la sesión de un platform-admin.
func snapshots(ctx context.Context, args []string, out, errOut io.Writer, e entornoSnapshots) int {
	var tenants []uuid.UUID
	fs := flag.NewFlagSet("clientes snapshots", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.Func("tenant", "tenant del snapshot (repetible; sin él, todos)", func(s string) error {
		id, err := uuid.Parse(s)
		if err != nil {
			return err
		}
		tenants = append(tenants, id)
		return nil
	})
	if err := fs.Parse(args); err != nil {
		return salidaError
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(errOut, "argumentos de más: %v\nuso: clientes snapshots [-tenant <uuid>]...\n", fs.Args())
		return salidaError
	}
	p, err := e.autenticar(ctx, out)
	if err != nil {
		_, _ = fmt.Fprintln(errOut, "error: sesión platform-admin:", err)
		return salidaError
	}
	_, _ = fmt.Fprintf(out, "sesión platform-admin: %s\n", p.Sub)
	n, err := e.solicitar(ctx, tenants)
	switch {
	case errors.Is(err, dominio.ErrNoEncontrado):
		_, _ = fmt.Fprintln(errOut, "error:", err, "(no se encoló ninguno)")
		return salidaInvalido
	case err != nil:
		_, _ = fmt.Fprintf(errOut, "error: %v (eventos encolados antes del error: %d; repetir es seguro)\n", err, n)
		return salidaError
	}
	_, _ = fmt.Fprintf(out, "eventos encolados: %d\n", n)
	return salidaOK
}

// solicitarSnapshots: el caso de uso del gRPC SolicitarSnapshots con el pool
// _app; los eventos los publica el relay del servicio.
func solicitarSnapshots(ctx context.Context, tenants []uuid.UUID) (int, error) {
	cfg, err := config.Load[ConfigSnapshots]("SV")
	if err != nil {
		return 0, err
	}
	pool, err := datos.Open(ctx, cfg.DSNApp)
	if err != nil {
		return 0, err
	}
	defer pool.Close()
	return aplicacion.NuevasReplicas(pg.NuevoRepositorio(pool)).SolicitarSnapshots(ctx, tenants)
}
