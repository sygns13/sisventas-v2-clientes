package dominio

import (
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/sygns13/sisventas-v2-libs-go/peru"
)

// CondicionSunat del contribuyente.
type CondicionSunat string

// Condiciones (H-CLI-03).
const (
	Habido   CondicionSunat = "HABIDO"
	NoHabido CondicionSunat = "NO_HABIDO"
	NoAplica CondicionSunat = "NO_APLICA" // el documento no es un RUC
	// Desconocido: sin consultar, el padrón no tiene el RUC, u otra condición
	// (NO HALLADO, PENDIENTE…). No bloquea el crédito: solo NO_HABIDO (R392).
	Desconocido CondicionSunat = "DESCONOCIDO"
)

// Fuentes de la condición.
const (
	FuenteAPI    = "API"
	FuenteManual = "MANUAL"
)

const maxEstado = 50

// DatosCondicion: lo que se sabe del contribuyente y de dónde salió.
type DatosCondicion struct {
	Condicion    CondicionSunat
	Estado       *string // ACTIVO, BAJA…
	ConsultadaEn *time.Time
	Fuente       *string // FuenteAPI o FuenteManual
}

// Consulta pendiente de la condición SUNAT; En nil = ninguna.
type Consulta struct {
	En       *time.Time // cuándo toca
	Intentos int        // fallidos seguidos
}

// Contribuyente: datos públicos del padrón del RUC.
type Contribuyente struct {
	RUC          string
	RazonSocial  string
	Direccion    *string
	Ubigeo       *string
	Condicion    CondicionSunat // nunca NoAplica
	Estado       *string
	ConsultadoEn time.Time
}

// DatosCondicion del contribuyente para un cliente con ese RUC.
func (x Contribuyente) DatosCondicion() DatosCondicion {
	return DatosCondicion{Condicion: x.Condicion, Estado: x.Estado, ConsultadaEn: &x.ConsultadoEn, Fuente: new(FuenteAPI)}
}

// ValidarRUC valida un RUC ya normalizado (CLI-R2), con el campo "ruc".
func ValidarRUC(ruc string) error {
	err := peru.ValidarRUC(ruc)
	if err == nil {
		return nil
	}
	if ruc == "" {
		err = peru.ErrVacio
	}
	return Validacion("ruc", mensajeDocumento(peru.TipoRUC, err))
}

// EsRUC: el documento es un RUC, y por eso tiene condición SUNAT.
func (d Documento) EsRUC() bool { return d.Tipo == peru.TipoRUC }

// condicionInicial de un documento recién registrado o cambiado (H-CLI-03).
func (d Documento) condicionInicial() DatosCondicion {
	if d.EsRUC() {
		return DatosCondicion{Condicion: Desconocido}
	}
	return DatosCondicion{Condicion: NoAplica}
}

// IniciarCondicion de un documento recién registrado o cambiado: la de la
// caché del padrón o, si no está, una consulta pendiente desde ahora. No hace
// nada si no es un RUC.
func (c Cliente) IniciarCondicion(cache *Contribuyente, ahora time.Time) Cliente {
	switch {
	case !c.Documento.EsRUC():
	case cache != nil:
		c.Condicion = cache.DatosCondicion()
	default:
		c.Consulta = Consulta{En: &ahora}
	}
	return c
}

// ConCondicion guarda el resultado de una consulta o de un registro manual y
// cierra la consulta pendiente. Con la misma condición y el mismo estado solo
// cambian la fecha y la fuente: no sube la versión (R394).
func (c Cliente) ConCondicion(d DatosCondicion) (nuevo Cliente, cambio bool, err error) {
	if !c.Documento.EsRUC() {
		return c, false, ErrNoEsRUC
	}
	cambio = c.Condicion.Condicion != d.Condicion || !mismoTexto(c.Condicion.Estado, d.Estado)
	c.Condicion, c.Consulta = d, Consulta{}
	if cambio {
		c.Version++
	}
	return c, cambio, nil
}

// PedirConsulta deja una consulta pendiente desde ahora. No sube la versión:
// la condición aún no cambia.
func (c Cliente) PedirConsulta(ahora time.Time) (Cliente, error) {
	if !c.Documento.EsRUC() {
		return c, ErrNoEsRUC
	}
	c.Consulta = Consulta{En: &ahora}
	return c, nil
}

// Espera entre reintentos: 1 min, 2, 4… hasta 6 h, sin rendirse.
const (
	esperaMinima = time.Minute
	esperaMaxima = 6 * time.Hour
)

// ConsultaFallida reprograma la consulta pendiente. La condición no cambia:
// la última conocida sigue valiendo (R395).
func (c Cliente) ConsultaFallida(ahora time.Time) Cliente {
	c.Consulta.Intentos++
	espera := esperaMaxima
	if n := c.Consulta.Intentos - 1; n < 9 { // 2^9 min > 6 h
		espera = min(esperaMinima<<n, esperaMaxima)
	}
	c.Consulta.En = new(ahora.Add(espera))
	return c
}

// CondicionManual valida lo que registra un usuario (CondicionSunatCambio del
// contrato). El estado se guarda en mayúsculas, como en el padrón.
func CondicionManual(condicion string, estado *string, ahora time.Time) (DatosCondicion, error) {
	errs := Errores{}
	d := DatosCondicion{Condicion: CondicionSunat(condicion), ConsultadaEn: &ahora, Fuente: new(FuenteManual)}
	switch d.Condicion {
	case Habido, NoHabido, Desconocido:
	default:
		errs.Agregar("condicionSunat", "Debe ser HABIDO, NO_HABIDO o DESCONOCIDO.")
	}
	if d.Estado = recortarONulo(estado); d.Estado != nil {
		d.Estado = new(strings.ToUpper(*d.Estado))
	}
	opcional(errs, "estadoContribuyente", d.Estado, maxEstado)
	return d, errs.Err()
}

// CondicionDelPadron traduce la condición de domicilio de SUNAT. Lo que no es
// HABIDO ni NO HABIDO queda Desconocido (R392).
func CondicionDelPadron(s string) CondicionSunat {
	switch strings.ReplaceAll(strings.Join(strings.Fields(strings.ToUpper(s)), " "), "_", " ") {
	case "HABIDO":
		return Habido
	case "NO HABIDO":
		return NoHabido
	}
	return Desconocido
}

// TextoDelPadron limpia un texto de una fuente externa: sin espacios de más ni
// caracteres de control, y recortado a maxRunas. nil si no trae nada ("", "-").
func TextoDelPadron(s string, maxRunas int) *string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || r == utf8.RuneError
	}), " ")
	if s == "" || strings.Trim(s, "-") == "" {
		return nil
	}
	if r := []rune(s); len(r) > maxRunas {
		s = strings.TrimSpace(string(r[:maxRunas]))
	}
	return &s
}

// NuevoContribuyente arma los datos que devuelve un proveedor. ok = false si
// no trae la razón social.
func NuevoContribuyente(ruc, razonSocial, direccion, ubigeo, condicion, estado string, ahora time.Time) (_ Contribuyente, ok bool) {
	nombre := TextoDelPadron(razonSocial, maxNombre)
	if nombre == nil {
		return Contribuyente{}, false
	}
	x := Contribuyente{
		RUC: ruc, RazonSocial: *nombre, Direccion: TextoDelPadron(direccion, maxDireccion),
		Condicion: CondicionDelPadron(condicion), ConsultadoEn: ahora,
	}
	if u := strings.TrimSpace(ubigeo); reUbigeo.MatchString(u) {
		x.Ubigeo = &u
	}
	if e := TextoDelPadron(estado, maxEstado); e != nil {
		x.Estado = new(strings.ToUpper(*e))
	}
	return x, true
}

func mismoTexto(a, b *string) bool {
	return a == b || a != nil && b != nil && *a == *b
}
