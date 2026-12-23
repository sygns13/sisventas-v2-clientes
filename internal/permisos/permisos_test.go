package permisos_test

import (
	"testing"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
	authkit "github.com/sygns13/sisventas-v2-libs-go/auth/testkit"
	"github.com/sygns13/sisventas-v2-libs-go/testkit"

	"github.com/sygns13/sisventas-v2-clientes/internal/permisos"
)

// La política embebida concede exactamente la matriz de 05 requirements §5.1.
func TestPolitica_Matriz(t *testing.T) {
	idp := authkit.NuevoIdP(t)
	cfg := idp.Config()
	cfg.Politica = permisos.Politica()
	v, err := auth.NewVerifier(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	for rol, want := range map[string]struct{ leer, editar, credito bool }{
		"empresa-owner":    {true, true, true},
		"empresa-admin":    {true, true, true},
		"vendedor":         {true, true, false},
		"cajero":           {true, true, false},
		"almacenero":       {true, false, false},
		"reportes-lectura": {true, false, false},
	} {
		p, err := v.Verify(t.Context(), idp.Firmar(idp.Usuario(testkit.TenantA, rol)))
		if err != nil {
			t.Fatalf("%s: %v", rol, err)
		}
		for perm, esperado := range map[string]bool{
			permisos.Leer: want.leer, permisos.Editar: want.editar, permisos.Credito: want.credito,
		} {
			if p.Puede(perm) != esperado {
				t.Errorf("%s: %s = %v, se esperaba %v", rol, perm, !esperado, esperado)
			}
		}
	}
}

// Cuentas de servicio del gRPC interno (T7). Una que no está en la política no
// tiene ningún permiso: svc-facturacion, a propósito.
func TestPolitica_Servicios(t *testing.T) {
	idp := authkit.NuevoIdP(t)
	cfg := idp.Config()
	cfg.Politica = permisos.Politica()
	v, err := auth.NewVerifier(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	for azp, want := range map[string][3]bool{
		"svc-migracion": {true, true, true}, "svc-ventas": {true, true, false}, "svc-reportes": {true, true, false},
		"svc-facturacion": {}, "svc-compras": {}, "svc-organizacion": {},
	} {
		p, err := v.Verify(t.Context(), idp.Firmar(idp.Servicio(azp)))
		if err != nil {
			t.Fatalf("%s: %v", azp, err)
		}
		if got := [3]bool{p.Puede(permisos.LeerReplica), p.Puede(permisos.Snapshots), p.Puede(permisos.SnapshotsTodos)}; got != want {
			t.Errorf("%s: %v, se esperaba %v", azp, got, want)
		}
		if p.Puede(permisos.Leer) || p.Puede(permisos.Editar) || p.Puede(permisos.Credito) {
			t.Errorf("%s tiene permisos de usuario", azp)
		}
	}
}
