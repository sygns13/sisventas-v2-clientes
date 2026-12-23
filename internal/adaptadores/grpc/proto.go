package grpcapi

import (
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/grpc/pb/sv/clientes/v1"
	"github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"
)

// aProto convierte la vista del cliente (la misma del data de los eventos) al
// mensaje del contrato.
func aProto(v aplicacion.ClienteVista) *pb.Cliente {
	out := &pb.Cliente{
		Id: v.ID.String(), TipoDocumento: v.TipoDocumento, NumeroDocumento: v.NumeroDocumento, Nombre: v.Nombre,
		NombreComercial: v.NombreComercial, Direccion: v.Direccion, Ubigeo: v.Ubigeo, Correos: v.Correos, Telefono: v.Telefono,
		EsClientesVarios: v.EsClientesVarios, EstadoContribuyente: v.EstadoContribuyente, Activo: v.Activo,
		// Un valor desconocido da 0 = UNSPECIFIED.
		CondicionSunat: pb.CondicionSunat(pb.CondicionSunat_value["CONDICION_SUNAT_"+v.CondicionSunat]),
		Version:        int32(v.Version), //nolint:gosec // G115: viene de una columna integer
		Credito: &pb.Credito{
			Linea: v.Credito.Linea, Usado: v.Credito.Usado, Disponible: v.Credito.Disponible,
			Bloqueado: v.Credito.Bloqueado, BloqueoManual: v.Credito.BloqueoManual,
		},
	}
	if t := v.CondicionConsultadaEn; t != nil {
		out.CondicionConsultadaEn = timestamppb.New(*t)
	}
	if m := v.Credito.MotivoBloqueo; m != nil {
		out.Credito.MotivoBloqueo = pb.MotivoBloqueo(pb.MotivoBloqueo_value["MOTIVO_BLOQUEO_"+*m])
	}
	return out
}
