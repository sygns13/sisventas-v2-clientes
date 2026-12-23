package generado

import (
	"os"
	"strings"
	"testing"
)

// El código generado corresponde a la copia vigente del SDL
// (contratos/graphql, task contratos:sync): si no, `task gql:gen`.
func TestGeneradoAlDia(t *testing.T) {
	b, err := os.ReadFile("../../../../contratos/graphql/clientes.graphql")
	if err != nil {
		t.Fatal(err)
	}
	contrato := strings.ReplaceAll(string(b), "\r\n", "\n")
	if sources[0].Input != contrato {
		t.Fatal("código GraphQL desactualizado respecto de contratos/graphql: ejecutar `task gql:gen`")
	}
}
