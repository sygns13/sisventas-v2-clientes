package httpapi

import (
	"net/http"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
	"github.com/sygns13/sisventas-v2-libs-go/problem"
)

// RequiereEmpresa va después de auth.HTTPMiddleware: deja pasar solo a
// usuarios con empresa activa (el tenant del token, ADR-005). platform-admin
// y las cuentas de servicio sin tenant explícito reciben 403 (H-IDN-01): las
// APIs de este servicio son de empresa.
func RequiereEmpresa(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := auth.FromContext(r.Context())
		if !ok {
			auth.EscribirError(w, r, auth.ErrSinPrincipal)
			return
		}
		if p.TenantID == uuid.Nil {
			w.Header().Set("WWW-Authenticate", `Bearer realm="sisventas", error="insufficient_scope"`)
			problem.Write(w, r, problem.Forbidden("Esta operación requiere una empresa activa."))
			return
		}
		next.ServeHTTP(w, r)
	})
}
