// Package catalogos copia los catálogos de referencia de contratos/catalogos
// a catalogos/ (P-ORG-04, decisión de T2: copia versionada) y genera la
// migración de datos que los carga (migrations/00002_catalogos.sql).
//
// La copia se verifica contra su manifiesto (catalogos.json: filas y SHA-256
// por archivo), y una prueba compara la copia con contratos cuando el repo
// hermano existe.
package catalogos

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Manifiesto: catalogos.json (mismo formato que contratos/catalogos).
type Manifiesto map[string]Catalogo

// Catalogo de un directorio del manifiesto (los campos que usa la migración).
type Catalogo struct {
	Publicador  string             `json:"publicador"`
	Version     string             `json:"version"`
	FechaFuente string             `json:"fecha_fuente"`
	Archivos    map[string]Archivo `json:"archivos"`
}

// Archivo: filas (sin encabezado) y SHA-256 de un CSV.
type Archivo struct {
	Filas  int    `json:"filas"`
	SHA256 string `json:"sha256"`
}

// tabla describe cómo se carga un CSV.
type tabla struct {
	catalogo, archivo, tabla string
	columnas                 []string // = encabezado del CSV
	nulables                 map[string]bool
	sinComillas              map[string]bool // booleanos y enteros
}

// Orden de carga.
var tablas = []tabla{
	{catalogo: "sunat-06", archivo: "tipos-documento-identidad.csv", tabla: "tipos_documento_identidad",
		columnas:    []string{"codigo", "abreviatura", "descripcion", "longitud_min", "longitud_max", "solo_digitos"},
		nulables:    map[string]bool{"longitud_min": true, "longitud_max": true},
		sinComillas: map[string]bool{"longitud_min": true, "longitud_max": true, "solo_digitos": true}},
}

// LeerManifiesto lee dir/catalogos.json.
func LeerManifiesto(dir string) (Manifiesto, error) {
	b, err := leer(filepath.Join(dir, "catalogos.json"))
	if err != nil {
		return nil, err
	}
	var m Manifiesto
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("catalogos.json: %w", err)
	}
	return m, nil
}

// Archivos devuelve las rutas relativas (catalogo/archivo.csv) que carga
// este servicio.
func Archivos() []string {
	out := make([]string, 0, len(tablas))
	for _, t := range tablas {
		out = append(out, t.catalogo+"/"+t.archivo)
	}
	return out
}

// Verificar comprueba que cada CSV de dir coincide con su manifiesto (SHA-256
// y filas) y que el manifiesto declara todos los que se cargan.
func Verificar(dir string) error {
	m, err := LeerManifiesto(dir)
	if err != nil {
		return err
	}
	for _, t := range tablas {
		esperado, ok := m[t.catalogo].Archivos[t.archivo]
		if !ok {
			return fmt.Errorf("%s/%s no está en catalogos.json", t.catalogo, t.archivo)
		}
		b, err := leer(filepath.Join(dir, t.catalogo, t.archivo))
		if err != nil {
			return err
		}
		s := sha256.Sum256(b)
		if hex.EncodeToString(s[:]) != esperado.SHA256 {
			return fmt.Errorf("%s/%s: SHA-256 distinto del manifiesto (la copia no es la de contratos)", t.catalogo, t.archivo)
		}
		filas, err := leerCSV(b, t.columnas)
		if err != nil {
			return fmt.Errorf("%s/%s: %w", t.catalogo, t.archivo, err)
		}
		if len(filas) != esperado.Filas {
			return fmt.Errorf("%s/%s: %d filas, el manifiesto dice %d", t.catalogo, t.archivo, len(filas), esperado.Filas)
		}
	}
	return nil
}

func leerCSV(b []byte, columnas []string) ([][]string, error) {
	filas, err := csv.NewReader(bytes.NewReader(b)).ReadAll()
	if err != nil {
		return nil, err
	}
	if len(filas) == 0 || strings.Join(filas[0], ",") != strings.Join(columnas, ",") {
		return nil, fmt.Errorf("encabezado distinto de %v", columnas)
	}
	return filas[1:], nil
}

// FiltrarManifiesto devuelve el catalogos.json de dir solo con los catálogos
// que carga este servicio: los de otros dueños (03, 07…) no cambian esta
// copia ni la migración ya aplicada.
func FiltrarManifiesto(dir string) ([]byte, error) {
	b, err := leer(filepath.Join(dir, "catalogos.json"))
	if err != nil {
		return nil, err
	}
	var todos map[string]json.RawMessage
	if err := json.Unmarshal(b, &todos); err != nil {
		return nil, fmt.Errorf("catalogos.json: %w", err)
	}
	propios := map[string]json.RawMessage{}
	for _, t := range tablas {
		c, ok := todos[t.catalogo]
		if !ok {
			return nil, fmt.Errorf("%s no está en catalogos.json", t.catalogo)
		}
		propios[t.catalogo] = c
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(propios); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// Copiar trae de origen (contratos/catalogos) a destino los archivos de
// Archivos() y el manifiesto filtrado, y verifica la copia.
func Copiar(origen, destino string) error {
	m, err := FiltrarManifiesto(origen)
	if err != nil {
		return err
	}
	if err := Escribir(filepath.Join(destino, "catalogos.json"), m); err != nil {
		return err
	}
	for _, rel := range Archivos() {
		b, err := leer(filepath.Join(origen, filepath.FromSlash(rel)))
		if err != nil {
			return err
		}
		if err := Escribir(filepath.Join(destino, filepath.FromSlash(rel)), b); err != nil {
			return err
		}
	}
	return Verificar(destino)
}

// GenerarSQL arma la migración goose que carga los catálogos de dir (ya
// verificados). Determinista: mismo dir → mismos bytes.
func GenerarSQL(dir string) ([]byte, error) {
	if err := Verificar(dir); err != nil {
		return nil, err
	}
	m, err := LeerManifiesto(dir)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	b.WriteString("-- GENERADO por `task catalogos:sync` (internal/catalogos) desde catalogos/, copia de\n")
	b.WriteString("-- contratos/catalogos. No editar a mano. Una versión nueva de un catálogo va en una migración\n")
	b.WriteString("-- NUEVA (nunca se reescribe esta, ya aplicada).\n")
	nombres := make([]string, 0, len(m))
	for n := range m {
		nombres = append(nombres, n)
	}
	sort.Strings(nombres)
	for _, n := range nombres {
		c := m[n]
		fmt.Fprintf(&b, "--   %s: %s — %s (%s)\n", n, c.Publicador, c.Version, c.FechaFuente)
	}
	b.WriteString("\n-- +goose Up\n")
	for _, t := range tablas {
		raw, err := leer(filepath.Join(dir, t.catalogo, t.archivo))
		if err != nil {
			return nil, err
		}
		filas, err := leerCSV(raw, t.columnas)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "\n-- %s/%s: %d filas, sha256 %s\n", t.catalogo, t.archivo,
			len(filas), m[t.catalogo].Archivos[t.archivo].SHA256)
		fmt.Fprintf(&b, "INSERT INTO %s (%s) VALUES\n", t.tabla, strings.Join(t.columnas, ", "))
		for i, f := range filas {
			vals := make([]string, len(f))
			for j, v := range f {
				col := t.columnas[j]
				switch {
				case v == "" && t.nulables[col]:
					vals[j] = "NULL"
				case t.sinComillas[col]:
					if strings.ContainsAny(v, "'\\;() ") {
						return nil, fmt.Errorf("%s: valor no literal en %s: %q", t.archivo, col, v)
					}
					vals[j] = v
				default:
					vals[j] = "'" + strings.ReplaceAll(v, "'", "''") + "'"
				}
			}
			fin := ","
			if i == len(filas)-1 {
				fin = ";"
			}
			fmt.Fprintf(&b, "  (%s)%s\n", strings.Join(vals, ", "), fin)
		}
	}
	b.WriteString("\n-- +goose Down\n")
	for i := len(tablas) - 1; i >= 0; i-- {
		fmt.Fprintf(&b, "DELETE FROM %s;\n", tablas[i].tabla)
	}
	return b.Bytes(), nil
}

// leer y Escribir: herramienta de desarrollo sobre rutas del propio repo (y
// del hermano contratos), no entrada de usuarios. Los archivos van a git:
// permisos normales de lectura.
func leer(ruta string) ([]byte, error) {
	return os.ReadFile(ruta) //nolint:gosec // G304: rutas del repo, ver arriba
}

// Escribir crea los directorios que falten y escribe el archivo (0644).
func Escribir(ruta string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(ruta), 0o755); err != nil { //nolint:gosec // G301: directorio versionado en git
		return err
	}
	return os.WriteFile(ruta, b, 0o644) //nolint:gosec // G306: archivo versionado en git
}
