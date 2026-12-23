// Package contratos mantiene copias versionadas de los contratos de Clientes,
// con un manifiesto SHA-256 cada una, como la copia de catálogos (R180):
//
//   - Eventos: JSON Schema de contratos/eventos (_comun, _tipos/clientes,
//     clientes/ y los que consume de caja/) en contratos/eventos/. Las pruebas de contrato de eventos
//     validan contra esta copia, así que corren también en la CI del servicio
//     (donde no está el repo contratos).
//   - Proto: contratos/proto/sv/clientes/v1 en contratos/proto/, la fuente de
//     los stubs del gRPC interno (task proto:gen, T7).
//   - GraphQL: contratos/graphql/clientes.graphql en contratos/graphql/, el
//     esquema del subgrafo (task gql:gen, T7).
package contratos

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Manifiesto: "<sha256>  <ruta relativa>" por línea, ordenado.
const Manifiesto = "MANIFIESTO.sha256"

// Copia describe qué se copia de un directorio de contratos: archivos con
// Sufijo bajo las rutas de Incluir (relativas, con "/"; una que termina en
// "/" incluye los archivos de ese directorio, sin subdirectorios).
type Copia struct {
	Nombre  string // para los mensajes: "esquemas", "proto", "SDL"
	Sync    string // tarea que regenera la copia
	Sufijo  string
	Incluir []string
}

// Eventos: JSON Schema de los eventos de Clientes y del saldo de Caja que
// consume: las pruebas validan con él lo que publica el productor falso.
var Eventos = Copia{
	Nombre: "esquemas", Sync: "task contratos:sync", Sufijo: ".schema.json",
	Incluir: []string{"_comun/", "_tipos/clientes.v1.schema.json", "clientes/", "caja/SaldoClienteActualizado.v1.schema.json"},
}

// Proto: el gRPC interno (design §3.2).
var Proto = Copia{
	Nombre: "proto", Sync: "task contratos:sync", Sufijo: ".proto",
	Incluir: []string{"sv/clientes/v1/"},
}

// GraphQL: el SDL del subgrafo de lectura (design §3.3, ADR-008).
var GraphQL = Copia{
	Nombre: "SDL", Sync: "task contratos:sync", Sufijo: ".graphql",
	Incluir: []string{"clientes.graphql"},
}

func (c Copia) incluido(rel string) bool {
	if !strings.HasSuffix(rel, c.Sufijo) {
		return false
	}
	for _, p := range c.Incluir {
		if rel == p || (strings.HasSuffix(p, "/") && strings.HasPrefix(rel, p) && !strings.Contains(rel[len(p):], "/")) {
			return true
		}
	}
	return false
}

func incluido(rel string) bool { return Eventos.incluido(rel) }

// Archivos, Copiar y Verificar sobre la copia de eventos.
func Archivos(dir string) ([]string, error) { return Eventos.Archivos(dir) }

// Copiar: Eventos.Copiar.
func Copiar(origen, destino string) error { return Eventos.Copiar(origen, destino) }

// Verificar: Eventos.Verificar.
func Verificar(dir string) error { return Eventos.Verificar(dir) }

// Archivos lista los archivos incluidos bajo dir (rutas relativas, ordenadas).
func (c Copia) Archivos(dir string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(dir, func(ruta string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, ruta)
		if err != nil {
			return err
		}
		if rel = filepath.ToSlash(rel); c.incluido(rel) {
			out = append(out, rel)
		}
		return nil
	})
	slices.Sort(out)
	return out, err
}

// Copiar reemplaza destino con los archivos de origen y escribe el
// manifiesto.
func (c Copia) Copiar(origen, destino string) error {
	archivos, err := c.Archivos(origen)
	if err != nil {
		return fmt.Errorf("contratos: listar %s: %w", origen, err)
	}
	if len(archivos) == 0 {
		return fmt.Errorf("contratos: %s no tiene %s para clientes", origen, c.Nombre)
	}
	if err := os.RemoveAll(destino); err != nil {
		return err
	}
	if err := os.MkdirAll(destino, 0o750); err != nil {
		return err
	}
	// os.Root: las rutas relativas no pueden salir de origen ni de destino.
	src, err := os.OpenRoot(origen)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	dst, err := os.OpenRoot(destino)
	if err != nil {
		return err
	}
	defer func() { _ = dst.Close() }()
	var man bytes.Buffer
	for _, rel := range archivos {
		b, err := src.ReadFile(rel)
		if err != nil {
			return err
		}
		if err := dst.MkdirAll(path.Dir(rel), 0o750); err != nil {
			return err
		}
		if err := dst.WriteFile(rel, b, 0o600); err != nil {
			return err
		}
		suma := sha256.Sum256(b)
		fmt.Fprintf(&man, "%s  %s\n", hex.EncodeToString(suma[:]), rel)
	}
	return dst.WriteFile(Manifiesto, man.Bytes(), 0o600)
}

// Verificar comprueba que la copia de dir cumple su manifiesto: mismos
// archivos y mismos SHA-256.
func (c Copia) Verificar(dir string) error {
	esperados, err := c.Manifiesto(dir)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	archivos, err := c.Archivos(dir)
	if err != nil {
		return err
	}
	var errs []error
	for _, rel := range archivos {
		b, err := root.ReadFile(rel)
		if err != nil {
			return err
		}
		suma := sha256.Sum256(b)
		switch esperada, ok := esperados[rel]; {
		case !ok:
			errs = append(errs, fmt.Errorf("%s no está en el manifiesto", rel))
		case esperada != hex.EncodeToString(suma[:]):
			errs = append(errs, fmt.Errorf("%s: SHA-256 distinto del manifiesto", rel))
		}
		delete(esperados, rel)
	}
	for rel := range esperados {
		errs = append(errs, fmt.Errorf("%s falta en la copia", rel))
	}
	if len(errs) > 0 {
		return fmt.Errorf("contratos: copia de %s alterada (ejecutar `%s`): %w", c.Nombre, c.Sync, errors.Join(errs...))
	}
	return nil
}

// Manifiesto lee el manifiesto de la copia de dir: ruta relativa → SHA-256.
func (c Copia) Manifiesto(dir string) (map[string]string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("contratos: %w (ejecutar `%s`)", err, c.Sync)
	}
	defer func() { _ = root.Close() }()
	man, err := root.ReadFile(Manifiesto)
	if err != nil {
		return nil, fmt.Errorf("contratos: %w (ejecutar `%s`)", err, c.Sync)
	}
	esperados := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(man))
	for sc.Scan() {
		suma, rel, ok := strings.Cut(sc.Text(), "  ")
		if !ok {
			return nil, fmt.Errorf("contratos: línea de manifiesto inválida %q", sc.Text())
		}
		esperados[rel] = suma
	}
	return esperados, sc.Err()
}

// Validador compila los esquemas de evento de dir.
type Validador struct {
	dir   string
	copia map[string]bool // archivos de la copia
	c     *jsonschema.Compiler
}

// NuevoValidador verifica la copia de dir y prepara el compilador (draft
// 2020-12, con format).
func NuevoValidador(dir string) (*Validador, error) {
	if err := Verificar(dir); err != nil {
		return nil, err
	}
	archivos, err := Archivos(dir)
	if err != nil {
		return nil, err
	}
	copia := map[string]bool{}
	for _, rel := range archivos {
		copia[rel] = true
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.AssertFormat()
	return &Validador{dir: dir, copia: copia, c: c}, nil
}

// Validar valida el sobre JSON de un evento contra el esquema de su type
// (pe.sisventas.<contexto>.<Evento>.v<N> → <contexto>/<Evento>.v<N>.schema.json).
func (v *Validador) Validar(tipo string, sobre []byte) error {
	partes := strings.Split(tipo, ".")
	if len(partes) != 5 || partes[0] != "pe" || partes[1] != "sisventas" {
		return fmt.Errorf("contratos: type %q inválido", tipo)
	}
	rel := partes[2] + "/" + partes[3] + "." + partes[4] + ".schema.json"
	if !v.copia[rel] {
		return fmt.Errorf("contratos: type %q no está en la copia", tipo)
	}
	abs, err := filepath.Abs(filepath.Join(v.dir, filepath.FromSlash(rel)))
	if err != nil {
		return err
	}
	esquema, err := v.c.Compile(abs)
	if err != nil {
		return fmt.Errorf("contratos: compilar esquema de %s: %w", tipo, err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(sobre))
	if err != nil {
		return err
	}
	return esquema.Validate(inst)
}
