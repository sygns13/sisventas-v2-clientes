// Comando catalogos: copia contratos/catalogos → catalogos/ y regenera
// migrations/00002_catalogos.sql (task catalogos:sync).
//
//	go run ./cmd/catalogos [-origen ../contratos/catalogos] [-destino catalogos] [-sql migrations/00002_catalogos.sql]
//	go run ./cmd/catalogos -solo-sql    # regenera la migración sin copiar
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/sygns13/sisventas-v2-clientes/internal/catalogos"
)

func main() {
	origen := flag.String("origen", "../contratos/catalogos", "catálogos de contratos")
	destino := flag.String("destino", "catalogos", "copia versionada en este repo")
	sql := flag.String("sql", "migrations/00002_catalogos.sql", "migración generada")
	soloSQL := flag.Bool("solo-sql", false, "no copiar; solo regenerar la migración desde -destino")
	flag.Parse()

	if !*soloSQL {
		salir(catalogos.Copiar(*origen, *destino))
		fmt.Printf("✔ copiados %v de %s a %s\n", catalogos.Archivos(), *origen, *destino)
	}
	b, err := catalogos.GenerarSQL(*destino)
	salir(err)
	salir(catalogos.Escribir(*sql, b))
	fmt.Printf("✔ %s (%d bytes)\n", *sql, len(b))
}

func salir(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
