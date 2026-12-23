package dominio

import (
	"net/mail"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	msgObligatorio = "Es obligatorio."
	msgLargo       = "Supera el máximo de caracteres."
	msgCaracteres  = "Tiene caracteres no permitidos."
)

// requerido valida un texto obligatorio, ya recortado.
func requerido(errs Errores, campo, v string, maxRunas int) {
	if v == "" {
		errs.Agregar(campo, msgObligatorio)
		return
	}
	formato(errs, campo, v, maxRunas)
}

// opcional valida un texto que puede no venir.
func opcional(errs Errores, campo string, v *string, maxRunas int) {
	if v != nil {
		formato(errs, campo, *v, maxRunas)
	}
}

// formato valida el largo y rechaza los caracteres de control (PostgreSQL no
// guarda U+0000).
func formato(errs Errores, campo, v string, maxRunas int) {
	switch {
	case utf8.RuneCountInString(v) > maxRunas:
		errs.Agregar(campo, msgLargo)
	case strings.ContainsFunc(v, unicode.IsControl):
		errs.Agregar(campo, msgCaracteres)
	}
}

// recortarONulo recorta un texto opcional; vacío = no informado.
func recortarONulo(v *string) *string {
	if v == nil {
		return nil
	}
	if s := strings.TrimSpace(*v); s != "" {
		return &s
	}
	return nil
}

// correoValido: una dirección sola ("a@b.pe"), sin nombre ni comentarios.
func correoValido(v string) bool {
	a, err := mail.ParseAddress(v)
	return err == nil && a.Name == "" && a.Address == v && !strings.ContainsFunc(v, unicode.IsSpace)
}
