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
