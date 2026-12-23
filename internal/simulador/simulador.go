// Package simulador imita la API de consulta de RUC (formato de Decolecta,
// ver internal/adaptadores/consulta) con datos inventados. Lo usan
// cmd/simulador-ruc (compose local) y las pruebas; nunca producción.
//
// La respuesta depende de los dígitos 9 y 10 del RUC (los dos anteriores al
// verificador), así cada caso es repetible:
//
//	01 NO HABIDO    02 NO HALLADO    03 HABIDO con BAJA DE OFICIO    04 no figura (404)
//	29 429 (Retry-After: 2)          50 500                          99 tarda Demora
//	otro: HABIDO, ACTIVO
package simulador

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/sygns13/sisventas-v2-libs-go/peru"
)

// Token que espera el simulador. No es un secreto: solo existe en local.
const Token = "simulador" //nolint:gosec // G101: valor público de prueba

// Demora de los RUC "lentos": más que el deadline de 3 s del servicio.
const Demora = 5 * time.Second

// Nuevo devuelve el handler. GET /health/live responde 200 sin token.
func Nuevo(token string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET /v1/sunat/ruc", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			responder(w, http.StatusUnauthorized, map[string]string{"message": "Unauthorized"})
			return
		}
		ruc := r.URL.Query().Get("numero")
		if peru.ValidarRUC(ruc) != nil {
			responder(w, http.StatusUnprocessableEntity, map[string]string{"message": "ruc no valido"})
			return
		}
		estado, condicion := "ACTIVO", "HABIDO"
		switch ruc[8:10] {
		case "01":
			condicion = "NO HABIDO"
		case "02":
			condicion = "NO HALLADO"
		case "03":
			estado = "BAJA DE OFICIO"
		case "04":
			responder(w, http.StatusNotFound, map[string]string{"message": "ruc no encontrado"})
			return
		case "29":
			w.Header().Set("Retry-After", "2")
			responder(w, http.StatusTooManyRequests, map[string]string{"message": "Too Many Requests"})
			return
		case "50":
			responder(w, http.StatusInternalServerError, map[string]string{"message": "Internal Server Error"})
			return
		case "99":
			t := time.NewTimer(Demora)
			defer t.Stop()
			select {
			case <-r.Context().Done():
				return
			case <-t.C:
			}
		}
		responder(w, http.StatusOK, map[string]any{
			"razon_social": "EMPRESA SIMULADA " + ruc[2:10] + " S.A.C.", "numero_documento": ruc, "estado": estado, "condicion": condicion,
			"direccion": "AV. SIMULADA NRO 123 ", "ubigeo": "150101", "distrito": "LIMA", "provincia": "LIMA",
			"departamento": "LIMA", "es_agente_retencion": false, "locales_anexos": nil,
		})
	})
	return mux
}

func responder(w http.ResponseWriter, estado int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(estado)
	_ = json.NewEncoder(w).Encode(v) // el cliente se fue: nada que hacer
}

// RUC arma uno válido de una empresa inventada cuyo caso (dígitos 9 y 10) es
// ese. serie distingue RUC del mismo caso (0 a 999999).
func RUC(serie int, caso string) string {
	base := []byte("20000000" + caso)
	for i := 7; i >= 2; i-- {
		base[i] = byte('0' + serie%10)
		serie /= 10
	}
	return string(append(base, peru.DigitoVerificadorRUC(string(base))))
}
