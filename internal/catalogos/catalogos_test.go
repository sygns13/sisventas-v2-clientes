package catalogos

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	dirCopia     = "../../catalogos"
	dirContratos = "../../../contratos/catalogos"
	migracion    = "../../migrations/00002_catalogos.sql"
)

// La copia versionada cumple su manifiesto.
func TestCopiaVerificada(t *testing.T) {
	if err := Verificar(dirCopia); err != nil {
		t.Fatal(err)
	}
}

// La migración versionada es exactamente la que genera la copia actual
// (si falla: task catalogos:sync).
func TestMigracionAlDia(t *testing.T) {
	got, err := GenerarSQL(dirCopia)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(migracion)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("migrations/00002_catalogos.sql no corresponde a catalogos/: ejecutar `task catalogos:sync`")
	}
}

// La copia es byte a byte la de contratos (si el repo hermano está; en la CI
// del servicio solo están libs-go y plataforma).
func TestCopiaIgualAContratos(t *testing.T) {
	if _, err := os.Stat(filepath.Join(dirContratos, "catalogos.json")); err != nil {
		t.Skip("sin ../contratos: se omite la comparación con la fuente")
	}
	m, err := FiltrarManifiesto(dirContratos)
	if err != nil {
		t.Fatal(err)
	}
	if copia, err := os.ReadFile(filepath.Join(dirCopia, "catalogos.json")); err != nil || !bytes.Equal(copia, m) {
		t.Errorf("catalogos.json difiere de contratos (err=%v): ejecutar `task catalogos:sync`", err)
	}
	for _, rel := range Archivos() {
		a, err := os.ReadFile(filepath.Join(dirCopia, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(dirContratos, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(a, b) {
			t.Errorf("%s difiere de contratos/catalogos: ejecutar `task catalogos:sync`", rel)
		}
	}
}

// Una copia alterada (sin actualizar el manifiesto) no genera migración.
func TestVerificarDetectaAlteracion(t *testing.T) {
	tmp := t.TempDir()
	if err := Copiar(dirCopia, tmp); err != nil {
		t.Fatal(err)
	}
	ruta := filepath.Join(tmp, "sunat-06", "tipos-documento-identidad.csv")
	b, _ := os.ReadFile(ruta)
	if err := os.WriteFile(ruta, bytes.Replace(b, []byte("Pasaporte"), []byte("Otro"), 1), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := GenerarSQL(tmp); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("se esperaba error de SHA-256, fue %v", err)
	}
}

func TestSQLEscapaYNulos(t *testing.T) {
	sql, err := GenerarSQL(dirCopia)
	if err != nil {
		t.Fatal(err)
	}
	s := string(sql)
	for _, want := range []string{
		"('1', 'DNI', 'Documento Nacional de Identidad', 8, 8, true)",
		"('4', 'CARNET EXT.', 'Carnet de extranjería', NULL, 12, false)",
		"-- +goose Down\nDELETE FROM tipos_documento_identidad;",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("falta %q", want)
		}
	}
}
