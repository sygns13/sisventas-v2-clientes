package dominio

import (
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/peru"
)

// Largos máximos del contrato (los del legado, salvo el correo).
const (
	maxNombre    = 500
	maxDireccion = 500
	maxTelefono  = 25
	maxCorreo    = 254
	maxCorreos   = 3 // L4
)

// "Clientes varios" (CLI-R4, R370): peru.ValidarDocumento rechaza su número a
// propósito, así que nadie puede registrarlo por la API.
const (
	VariosTipo   = "0"
	VariosNumero = "-"
	VariosNombre = "Clientes varios"
)

// CondicionSunat del contribuyente.
type CondicionSunat string

// Condiciones (H-CLI-03).
const (
	Habido      CondicionSunat = "HABIDO"
	NoHabido    CondicionSunat = "NO_HABIDO"
	NoAplica    CondicionSunat = "NO_APLICA" // el documento no es un RUC
	Desconocido CondicionSunat = "DESCONOCIDO"
)

// Documento de identidad: tipo del catálogo SUNAT 06 y número normalizado.
type Documento struct {
	Tipo, Numero string
}

// Normalizar aplica R371 al número.
func (d Documento) Normalizar() Documento {
	return Documento{Tipo: strings.TrimSpace(d.Tipo), Numero: peru.Normalizar(d.Numero)}
}

// Validar aplica CLI-R2 al número ya normalizado. tipo es la fila del
// catálogo; nil = tipo inexistente o inactivo.
func (d Documento) Validar(tipo *peru.Tipo) Errores {
	errs := Errores{}
	if tipo == nil {
		msg := "No es un tipo de documento disponible del catálogo SUNAT 06."
		if d.Tipo == "" {
			msg = msgObligatorio
		}
		errs.Agregar("tipoDocumento", msg)
		if d.Numero == "" {
			errs.Agregar("numeroDocumento", msgObligatorio)
		}
		return errs
	}
	if err := peru.ValidarDocumento(*tipo, d.Numero); err != nil {
		errs.Agregar("numeroDocumento", mensajeDocumento(d.Tipo, err))
	}
	return errs
}

func mensajeDocumento(tipo string, err error) string {
	switch {
	case errors.Is(err, peru.ErrVacio):
		return msgObligatorio
	case tipo == peru.TipoRUC && (errors.Is(err, peru.ErrLongitud) || errors.Is(err, peru.ErrNoNumerico)):
		return "El RUC debe tener 11 dígitos."
	case tipo == peru.TipoRUC:
		return "El RUC no es válido."
	case tipo == peru.TipoDNI:
		return "El DNI debe tener 8 dígitos."
	case errors.Is(err, peru.ErrLongitud):
		return "No tiene la cantidad de caracteres de ese tipo de documento."
	}
	return msgCaracteres
}

// condicionInicial de un documento recién registrado o cambiado (H-CLI-03).
func (d Documento) condicionInicial() DatosCondicion {
	if d.Tipo == peru.TipoRUC {
		return DatosCondicion{Condicion: Desconocido}
	}
	return DatosCondicion{Condicion: NoAplica}
}

// DatosCondicion: lo que se sabe del contribuyente y de dónde salió.
type DatosCondicion struct {
	Condicion    CondicionSunat
	Estado       *string // ACTIVO, BAJA…
	ConsultadaEn *time.Time
	Fuente       *string // API o MANUAL
}

// DatosCliente: lo que el usuario envía (ClienteDatos del contrato).
type DatosCliente struct {
	Documento       Documento
	Nombre          string
	NombreComercial *string
	Direccion       *string
	Ubigeo          *string
	Correos         []string
	Telefono        *string
}

// Normalizar recorta los textos y normaliza el documento.
func (d DatosCliente) Normalizar() DatosCliente {
	d.Documento = d.Documento.Normalizar()
	d.Nombre = strings.TrimSpace(d.Nombre)
	d.NombreComercial = recortarONulo(d.NombreComercial)
	d.Direccion = recortarONulo(d.Direccion)
	d.Telefono = recortarONulo(d.Telefono)
	correos := make([]string, len(d.Correos)) // nunca nil: en JSON es []
	for i, c := range d.Correos {
		correos[i] = strings.TrimSpace(c)
	}
	d.Correos = correos
	return d
}

var reUbigeo = regexp.MustCompile(`^[0-9]{6}$`)

// Validar revisa los datos ya normalizados. La unicidad (CLI-R1) la verifica
// el caso de uso.
func (d DatosCliente) Validar(tipo *peru.Tipo) Errores {
	errs := d.Documento.Validar(tipo)
	requerido(errs, "nombre", d.Nombre, maxNombre)
	opcional(errs, "nombreComercial", d.NombreComercial, maxNombre)
	opcional(errs, "direccion", d.Direccion, maxDireccion)
	opcional(errs, "telefono", d.Telefono, maxTelefono)
	if d.Ubigeo != nil && !reUbigeo.MatchString(*d.Ubigeo) {
		errs.Agregar("ubigeo", "Debe tener 6 dígitos.")
	}
	validarCorreos(errs, d.Correos)
	return errs
}

func validarCorreos(errs Errores, correos []string) {
	if len(correos) > maxCorreos {
		errs.Agregar("correos", "Se admiten hasta 3 correos.")
		return
	}
	vistos := map[string]bool{}
	for _, c := range correos {
		clave := strings.ToLower(c)
		switch {
		case len(c) > maxCorreo || !correoValido(c):
			errs.Agregar("correos", "Hay un correo que no es válido.")
			return
		case vistos[clave]:
			errs.Agregar("correos", "Hay un correo repetido.")
			return
		}
		vistos[clave] = true
	}
}

// Cliente: el adquirente (H-CLI-01). Nunca se borra: se desactiva (CLI-R5).
type Cliente struct {
	ID uuid.UUID
	DatosCliente
	EsVarios  bool
	Condicion DatosCondicion
	Credito   Credito
	Activo    bool
	Version   int
}

// NuevoCliente arma un cliente activo, sin crédito, versión 1.
func NuevoCliente(id uuid.UUID, d DatosCliente) Cliente {
	return Cliente{ID: id, DatosCliente: d, Condicion: d.Documento.condicionInicial(), Activo: true, Version: 1}
}

// NuevoClientesVarios arma el cliente genérico del tenant (H-CLI-04).
func NuevoClientesVarios(id uuid.UUID) Cliente {
	c := NuevoCliente(id, DatosCliente{
		Documento: Documento{Tipo: VariosTipo, Numero: VariosNumero}, Nombre: VariosNombre, Correos: []string{},
	})
	c.EsVarios = true
	return c
}

// Modificar aplica los datos y sube la versión. No cambia el crédito ni el
// estado. Si cambia el documento es otro contribuyente: la condición SUNAT
// vuelve a la inicial, y con línea de crédito exige puedeCredito (R380).
func (c Cliente) Modificar(d DatosCliente, puedeCredito bool) (Cliente, error) {
	if c.EsVarios {
		return c, ErrInmutable
	}
	if c.Documento != d.Documento {
		if c.Credito.Linea > 0 && !puedeCredito {
			return c, ErrRequiereCredito
		}
		c.Condicion = d.Documento.condicionInicial()
	}
	c.DatosCliente = d
	c.Version++
	return c, nil
}

// ConActivo cambia el estado; sin cambio no sube la versión.
func (c Cliente) ConActivo(activo bool) (nuevo Cliente, cambio bool, err error) {
	switch {
	case c.Activo == activo:
		return c, false, nil
	case c.EsVarios:
		return c, false, ErrInmutable
	}
	c.Activo = activo
	c.Version++
	return c, true, nil
}
