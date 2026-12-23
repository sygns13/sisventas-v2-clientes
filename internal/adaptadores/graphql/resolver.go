package graphqlapi

import "github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"

// Resolver raíz del subgrafo (fuera de clientes.resolvers.go: gqlgen
// reescribe ese archivo). Cada consulta y cada entidad verifica
// clientes:leer (requirements §5.1); los campos cuelgan de ellas.
type Resolver struct {
	c *aplicacion.Consultas
}
