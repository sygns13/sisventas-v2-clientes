// Package sintetico genera clientes de prueba inventados en cantidad (CLI-NF1:
// 50 000 por tenant). Son deterministas: el mismo n da los mismos datos.
package sintetico

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Inactivos: los clientes múltiplos de 23 están inactivos. Es primo relativo
// de la cantidad de apellidos y nombres.
const Inactivos = 23

// EsRUC: uno de cada tres clientes es una empresa con RUC; el resto, DNI.
func EsRUC(i int) bool { return i%3 == 0 }

// Documento (tipo y número) del cliente i (1…n). El dígito verificador del RUC
// no es válido, a propósito: no es el de nadie.
func Documento(i int) (tipo, numero string) {
	if EsRUC(i) {
		return "6", fmt.Sprintf("209%08d", i)
	}
	return "1", fmt.Sprintf("9%07d", i)
}

// Apellidos y Nombres que aparecen en los clientes, con tildes y eñes.
var (
	Apellidos = []string{
		"Quispe", "Flores", "Sánchez", "García", "Rodríguez", "Rojas", "Huamán", "Mamani", "Vásquez", "Ramos",
		"López", "Díaz", "Núñez", "Peña", "Chávez", "Castillo", "Espinoza", "Ñahui", "Córdova", "Zevallos",
	}
	Nombres = []string{"María", "José", "Luis", "Rosa", "Carlos", "Ana", "Jesús", "Sofía", "Ángel", "Lucía", "Raúl"}
)

// Cargar inserta n clientes en el tenant de la transacción
// (datos.InTenantTx, rol de la app).
func Cargar(ctx context.Context, tx pgx.Tx, tenant uuid.UUID, n int) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO clientes (id, tenant_id, tipo_documento, numero_documento, nombre, nombre_comercial, direccion, ubigeo, correos, telefono,
		                      condicion_sunat, linea_credito, activo)
		SELECT gen_random_uuid(), $1,
		       CASE WHEN g % 3 = 0 THEN '6' ELSE '1' END,
		       CASE WHEN g % 3 = 0 THEN '209' || lpad(g::text, 8, '0') ELSE '9' || lpad(g::text, 7, '0') END,
		       CASE WHEN g % 3 = 0 THEN 'Comercial ' || a.x || ' ' || m.x || ' ' || md5(g::text)::varchar(4) || ' S.A.C.'
		            ELSE a.x || ' ' || b.x || ', ' || m.x || ' ' || md5(g::text)::varchar(4) END,
		       CASE WHEN g % 6 = 0 THEN 'Bodega ' || a.x END,
		       'Jr. Los Cedros ' || g || ', Urb. San Martín', '150101', ARRAY['c' || g || '@correo.example'], '9' || lpad(g::text, 8, '0'),
		       CASE WHEN g % 3 = 0 THEN 'HABIDO' ELSE 'NO_APLICA' END, CASE WHEN g % 4 = 0 THEN 1500 ELSE 0 END, g % $5::int <> 0
		  FROM generate_series(1, $2::int) g,
		       LATERAL (SELECT ($3::text[])[1 + g % cardinality($3::text[])] AS x) a,
		       LATERAL (SELECT ($3::text[])[1 + (g / 7) % cardinality($3::text[])] AS x) b,
		       LATERAL (SELECT ($4::text[])[1 + g % cardinality($4::text[])] AS x) m`,
		tenant, n, Apellidos, Nombres, Inactivos)
	if err != nil {
		return fmt.Errorf("sintetico: %w", err)
	}
	return nil
}
