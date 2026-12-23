// Simulador de la API de consulta de RUC para el stack local (05-clientes T6;
// casos en internal/simulador). No arranca con SV_ENV distinto de local.
//
//	simulador-ruc          sirve en :8080
//	simulador-ruc salud    healthcheck del contenedor distroless
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/sygns13/sisventas-v2-libs-go/httpx"

	"github.com/sygns13/sisventas-v2-clientes/internal/simulador"
)

const addr = ":8080"

func main() {
	run := servir
	if len(os.Args) > 1 && os.Args[1] == "salud" {
		run = salud
	}
	if err := run(); err != nil {
		slog.Error("simulador-ruc", slog.Any("error", err))
		os.Exit(1)
	}
}

func servir() error {
	if e := os.Getenv("SV_ENV"); e != "local" {
		return errors.New("simulador-ruc: solo se admite con SV_ENV=local")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv := &http.Server{Addr: addr, Handler: simulador.Nuevo(simulador.Token), ReadHeaderTimeout: 5 * time.Second}
	slog.Info("escuchando", slog.String("addr", addr))
	return httpx.Run(ctx, srv, 5*time.Second)
}

func salud() error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1"+addr+"/health/live", nil)
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return errors.New(res.Status)
	}
	return nil
}
