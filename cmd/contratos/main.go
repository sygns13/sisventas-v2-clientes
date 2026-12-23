// Comando contratos: copia del repo contratos a este repo lo que usa Clientes
// (JSON Schema de eventos, proto y SDL del subgrafo), con manifiesto SHA-256 (task contratos:sync).
//
//	go run ./cmd/contratos [-origen ../contratos] [-destino contratos]
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/sygns13/sisventas-v2-clientes/internal/contratos"
)

func main() {
	origen := flag.String("origen", "../contratos", "repo contratos")
	destino := flag.String("destino", "contratos", "copias versionadas en este repo")
	flag.Parse()

	for dir, c := range map[string]contratos.Copia{"eventos": contratos.Eventos, "proto": contratos.Proto, "graphql": contratos.GraphQL} {
		de, a := filepath.Join(*origen, dir), filepath.Join(*destino, dir)
		if err := c.Copiar(de, a); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		archivos, _ := c.Archivos(a)
		fmt.Printf("✔ copiados %d archivos de %s a %s\n", len(archivos), de, a)
	}
}
