//go:build e2e

package e2e_test

// clientes snapshots (05-clientes T9, R406) dentro del contenedor del
// servicio, con la sesión platform-admin por device grant (sv-orgctl) que la
// prueba aprueba como un navegador: encola el ClientesSnapshot de la empresa B
// y el relay lo publica. Un usuario de empresa sale con 1 y un tenant
// inexistente con 3. Requiere la imagen del servicio al día (`task up`).

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sygns13/sisventas-v2-libs-go/auth/testkit/kc"
)

func TestE2E_Snapshots(t *testing.T) {
	dominio := env(t, "SV_DOMINIO", "sisventas.localhost")
	c := cliente(t)
	idp := kc.Nuevo(t, "https://auth."+dominio+"/realms/sisventas", c)

	// B necesita algún cliente para ser un tenant de Clientes (R405).
	numero := "E2E" + strings.ToUpper(uuid.NewString()[:8])
	defer limpiar(t, kc.TenantB, numero)
	if r := pedir(t, c, http.MethodPost, "https://app."+dominio+"/api/"+svc+"/clientes", map[string]string{
		"Authorization": "Bearer " + idp.Token(t, kc.AdminB), "Content-Type": "application/json", "Idempotency-Key": numero,
	}, fmt.Sprintf(`{"tipoDocumento":"7","numeroDocumento":%q,"nombre":"Cliente e2e snapshots"}`, numero)); r.estado != http.StatusCreated {
		t.Fatalf("POST /clientes = %d %s", r.estado, r.cuerpo)
	}
	contar := func() (total, pendientes int) {
		t.Helper()
		if err := enTenant(t.Context(), t, kc.TenantB, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE publicado_en IS NULL)
			    FROM outbox WHERE tenant_id = $1 AND tipo LIKE '%.ClientesSnapshot.v1'`, kc.TenantB).Scan(&total, &pendientes)
		}); err != nil {
			t.Fatal(err)
		}
		return total, pendientes
	}
	comando := func(email, pass string, secreto *string, tenant string) (int, string) {
		t.Helper()
		return kc.EjecutarConDispositivo(t, idp.AprobarDispositivo(t, email, pass, secreto),
			"docker", "exec", "sisventas-v2-"+svc+"-1", "/"+svc, "snapshots", "-tenant", tenant)
	}
	antes, _ := contar()

	// Un usuario de empresa no puede.
	var sinUso, secreto string
	if codigo, out := comando(kc.AdminB, idp.Preparar(t, kc.AdminB), &sinUso, kc.TenantB.String()); codigo != 1 ||
		!strings.Contains(out, "platform-admin") {
		t.Fatalf("usuario de empresa: código %d\n%s", codigo, out)
	}
	if n, _ := contar(); n != antes {
		t.Fatalf("sin sesión de plataforma se encolaron %d eventos", n-antes)
	}

	pass := idp.Preparar(t, kc.Plataforma)
	if codigo, out := comando(kc.Plataforma, pass, &secreto, kc.TenantB.String()); codigo != 0 ||
		!strings.Contains(out, "eventos encolados: 1") {
		t.Fatalf("snapshots: código %d\n%s", codigo, out)
	}
	esperar(t, "ClientesSnapshot de B publicado", func() bool {
		total, pendientes := contar()
		return total == antes+1 && pendientes == 0
	})

	kc.EsperarOtroTOTP()
	if codigo, out := comando(kc.Plataforma, pass, &secreto, uuid.NewString()); codigo != 3 {
		t.Fatalf("tenant inexistente: código %d\n%s", codigo, out)
	}
}
