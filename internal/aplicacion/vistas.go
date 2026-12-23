package aplicacion

import (
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
)

// Tipos de evento (contratos/eventos/clientes, design §4).
const (
	TipoClienteRegistrado  = "pe.sisventas.clientes.ClienteRegistrado.v1"
	TipoClienteActualizado = "pe.sisventas.clientes.ClienteActualizado.v1"
)

// ClienteVista: Cliente del contrato REST y de _tipos/clientes (data de los
// eventos Cliente*). Lleva datos personales: no registrarla en logs (CLI-NF3).
type ClienteVista struct {
	ID                    uuid.UUID    `json:"id"`
	TipoDocumento         string       `json:"tipoDocumento"`
	NumeroDocumento       string       `json:"numeroDocumento"`
	Nombre                string       `json:"nombre"`
	NombreComercial       *string      `json:"nombreComercial"`
	Direccion             *string      `json:"direccion"`
	Ubigeo                *string      `json:"ubigeo"`
	Correos               []string     `json:"correos"`
	Telefono              *string      `json:"telefono"`
	EsClientesVarios      bool         `json:"esClientesVarios"`
	CondicionSunat        string       `json:"condicionSunat"`
	EstadoContribuyente   *string      `json:"estadoContribuyente"`
	CondicionConsultadaEn *time.Time   `json:"condicionConsultadaEn"`
	Credito               CreditoVista `json:"credito"`
	Activo                bool         `json:"activo"`
	Version               int          `json:"version"`
}

// CreditoVista: Credito del contrato, con lo derivado (CLI-R3).
type CreditoVista struct {
	Linea         string  `json:"linea"`
	Usado         string  `json:"usado"`
	Disponible    string  `json:"disponible"`
	Bloqueado     bool    `json:"bloqueado"`
	BloqueoManual bool    `json:"bloqueoManual"`
	MotivoBloqueo *string `json:"motivoBloqueo"`
}

// VistaCliente convierte la entidad.
func VistaCliente(c dominio.Cliente) ClienteVista {
	v := ClienteVista{
		ID: c.ID, TipoDocumento: c.Documento.Tipo, NumeroDocumento: c.Documento.Numero, Nombre: c.Nombre,
		NombreComercial: c.NombreComercial, Direccion: c.Direccion, Ubigeo: c.Ubigeo, Correos: c.Correos,
		Telefono: c.Telefono, EsClientesVarios: c.EsVarios, CondicionSunat: string(c.Condicion.Condicion),
		EstadoContribuyente: c.Condicion.Estado, Activo: c.Activo, Version: c.Version,
		Credito: CreditoVista{
			Linea: c.Credito.Linea.String(), Usado: c.Credito.Usado.String(), Disponible: c.Disponible().String(),
			BloqueoManual: c.Credito.BloqueoManual,
		},
	}
	if v.Correos == nil {
		v.Correos = []string{}
	}
	if t := c.Condicion.ConsultadaEn; t != nil {
		v.CondicionConsultadaEn = new(t.UTC())
	}
	if m := c.MotivoBloqueo(); m != "" {
		v.Credito.Bloqueado, v.Credito.MotivoBloqueo = true, new(string(m))
	}
	return v
}

// ContribuyenteVista: Contribuyente del contrato REST (prellenado).
type ContribuyenteVista struct {
	RUC                 string    `json:"ruc"`
	RazonSocial         string    `json:"razonSocial"`
	Direccion           *string   `json:"direccion"`
	Ubigeo              *string   `json:"ubigeo"`
	CondicionSunat      string    `json:"condicionSunat"`
	EstadoContribuyente *string   `json:"estadoContribuyente"`
	ConsultadoEn        time.Time `json:"consultadoEn"`
}

// VistaContribuyente convierte los datos del padrón.
func VistaContribuyente(x dominio.Contribuyente) ContribuyenteVista {
	return ContribuyenteVista{
		RUC: x.RUC, RazonSocial: x.RazonSocial, Direccion: x.Direccion, Ubigeo: x.Ubigeo,
		CondicionSunat: string(x.Condicion), EstadoContribuyente: x.Estado, ConsultadoEn: x.ConsultadoEn.UTC(),
	}
}
