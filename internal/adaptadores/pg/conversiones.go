package pg

import (
	"fmt"
	"math/big"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/pg/sqlc"
	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
)

func aCliente(f sqlc.ClienteParaActualizarRow) (dominio.Cliente, error) {
	linea, err := deNumeric(f.LineaCredito)
	if err != nil {
		return dominio.Cliente{}, err
	}
	usado, err := deNumeric(f.CreditoUsado)
	if err != nil {
		return dominio.Cliente{}, err
	}
	return dominio.Cliente{
		ID: f.ID,
		DatosCliente: dominio.DatosCliente{
			Documento: dominio.Documento{Tipo: f.TipoDocumento, Numero: f.NumeroDocumento}, Nombre: f.Nombre,
			NombreComercial: deTexto(f.NombreComercial), Direccion: deTexto(f.Direccion), Ubigeo: deTexto(f.Ubigeo),
			Correos: f.Correos, Telefono: deTexto(f.Telefono),
		},
		EsVarios: f.EsClientesVarios,
		Condicion: dominio.DatosCondicion{
			Condicion: dominio.CondicionSunat(f.CondicionSunat), Estado: deTexto(f.EstadoContribuyente),
			ConsultadaEn: deInstante(f.CondicionConsultadaEn), Fuente: deTexto(f.CondicionFuente),
		},
		Consulta: dominio.Consulta{En: deInstante(f.CondicionConsultarEn), Intentos: int(f.CondicionIntentos)},
		Credito: dominio.Credito{
			Linea: linea, BloqueoManual: f.CreditoBloqueado, Usado: usado, UsadoVersion: f.CreditoUsadoVersion,
		},
		Activo: f.Activo, Version: int(f.Version),
	}, nil
}

func aTexto(s *string) pgtype.Text {
	if s == nil {
		return pgtype.Text{}
	}
	return pgtype.Text{String: *s, Valid: true}
}

func deTexto(t pgtype.Text) *string {
	if !t.Valid {
		return nil
	}
	return &t.String
}

func aInstante(t *time.Time) pgtype.Timestamptz {
	if t == nil {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: *t, Valid: true}
}

func deInstante(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	return &t.Time
}

func deInt2(n pgtype.Int2) *int {
	if !n.Valid {
		return nil
	}
	return new(int(n.Int16))
}

func aNumeric(d dominio.Dinero) pgtype.Numeric {
	return pgtype.Numeric{Int: big.NewInt(int64(d)), Exp: -dominio.EscalaDinero, Valid: true}
}

// deNumeric convierte sin pasar por float (ADR-013). Las columnas son
// numeric(18,2) NOT NULL: otra escala o un valor que no cabe es un error.
func deNumeric(n pgtype.Numeric) (dominio.Dinero, error) {
	exp := n.Exp + dominio.EscalaDinero
	if !n.Valid || n.NaN || n.InfinityModifier != pgtype.Finite || n.Int == nil || exp < 0 {
		return 0, fmt.Errorf("pg: numeric fuera de rango (exp %d)", n.Exp)
	}
	v := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(exp)), nil)
	if v.Mul(v, n.Int); !v.IsInt64() {
		return 0, fmt.Errorf("pg: numeric fuera de rango (exp %d)", n.Exp)
	}
	return dominio.Dinero(v.Int64()), nil
}
