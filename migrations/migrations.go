// Package migrations embebe las migraciones goose del servicio (datos.Migrate).
package migrations

import "embed"

// FS: archivos *.sql de este directorio.
//
//go:embed *.sql
var FS embed.FS
