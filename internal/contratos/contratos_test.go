package contratos

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	dirCopia     = "../../contratos/eventos"
	dirContratos = "../../../contratos/eventos"
)

var copias = map[string]Copia{"eventos": Eventos, "proto": Proto, "graphql": GraphQL}

// Las copias versionadas cumplen su manifiesto.
func TestCopiaVerificada(t *testing.T) {
	for dir, c := range copias {
		if err := c.Verificar(filepath.Join("../../contratos", dir)); err != nil {
			t.Error(err)
		}
	}
}

// Las copias son byte a byte las de contratos (si el repo hermano está; en
// la CI del servicio solo están libs-go y plataforma).
func TestCopiaIgualAContratos(t *testing.T) {
	if _, err := os.Stat(filepath.Join(dirContratos, "_comun")); err != nil {
		t.Skip("sin ../contratos: se omite la comparación con la fuente")
	}
	for dir, c := range copias {
		dirFuente, dirCopia := filepath.Join("../../../contratos", dir), filepath.Join("../../contratos", dir)
		fuente, err := c.Archivos(dirFuente)
		if err != nil {
			t.Fatal(err)
		}
		copia, err := c.Archivos(dirCopia)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Join(fuente, ",") != strings.Join(copia, ",") {
			t.Fatalf("archivos distintos de contratos/%s: ejecutar `%s`\nfuente %v\ncopia  %v", dir, c.Sync, fuente, copia)
		}
		for _, rel := range fuente {
			a, _ := os.ReadFile(filepath.Join(dirCopia, filepath.FromSlash(rel)))
			b, _ := os.ReadFile(filepath.Join(dirFuente, filepath.FromSlash(rel)))
			if !bytes.Equal(a, b) {
				t.Errorf("%s difiere de contratos/%s: ejecutar `%s`", rel, dir, c.Sync)
			}
		}
	}
}

func TestVerificarDetectaAlteracion(t *testing.T) {
	tmp := t.TempDir()
	if err := Copiar(dirCopia, tmp); err != nil {
		t.Fatal(err)
	}
	if err := Verificar(tmp); err != nil {
		t.Fatal(err)
	}
	ruta := filepath.Join(tmp, "clientes", "ClienteRegistrado.v1.schema.json")
	b, _ := os.ReadFile(ruta)
	if err := os.WriteFile(ruta, append(b, ' '), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Verificar(tmp); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("se esperaba error de SHA-256, fue %v", err)
	}
	if err := os.Remove(ruta); err != nil {
		t.Fatal(err)
	}
	if err := Verificar(tmp); err == nil || !strings.Contains(err.Error(), "falta") {
		t.Fatalf("se esperaba archivo faltante, fue %v", err)
	}
}

func TestIncluido(t *testing.T) {
	for rel, want := range map[string]bool{
		"_comun/sobre.v1.schema.json":                 true,
		"_tipos/clientes.v1.schema.json":              true,
		"_tipos/organizacion.v1.schema.json":          false,
		"clientes/ClienteRegistrado.v1.schema.json":   true,
		"clientes/ejemplos/ClienteRegistrado.v1.json": false,
		"caja/SaldoClienteActualizado.v1.schema.json": true,
		"caja/CobroRegistrado.v1.schema.json":         false,
		"ventas/VentaConfirmada.v1.schema.json":       false,
	} {
		if got := incluido(rel); got != want {
			t.Errorf("%s: %v, se esperaba %v", rel, got, want)
		}
	}
}

// El validador acepta el ejemplo del contrato y rechaza un payload incompleto.
func TestValidador(t *testing.T) {
	v, err := NuevoValidador(dirCopia)
	if err != nil {
		t.Fatal(err)
	}
	for ejemplo, tipo := range map[string]string{
		"clientes/ejemplos/ClienteActualizado.v1.json":  "pe.sisventas.clientes.ClienteActualizado.v1",
		"caja/ejemplos/SaldoClienteActualizado.v1.json": "pe.sisventas.caja.SaldoClienteActualizado.v1",
	} {
		if b, err := os.ReadFile(filepath.Join(dirContratos, filepath.FromSlash(ejemplo))); err == nil {
			if err := v.Validar(tipo, b); err != nil {
				t.Fatalf("el ejemplo del contrato no valida: %v", err)
			}
		}
	}
	if err := v.Validar("pe.sisventas.clientes.ClienteRegistrado.v1", []byte(`{"specversion":"1.0"}`)); err == nil {
		t.Fatal("un sobre incompleto debe fallar")
	}
	if err := v.Validar("pe.sisventas.ventas.VentaConfirmada.v1", []byte(`{}`)); err == nil {
		t.Fatal("un type ajeno debe fallar")
	}
}
