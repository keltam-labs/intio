package sunat

import (
	"errors"
	"fmt"
	"slices"
)

// Class dice qué se sabe de un envío que no terminó en un CDR.
type Class string

const (
	// NotSent: la conexión nunca se abrió. SUNAT no recibió nada.
	NotSent Class = "not_sent"
	// Unknown: no se sabe si SUNAT registró el comprobante. No es un rechazo.
	Unknown Class = "unknown"
	// Refused: SUNAT rechazó el contenido. El número no se reutiliza.
	Refused Class = "refused"
	// Credentials: usuario, clave o perfil incorrectos.
	Credentials Class = "credentials"
	// Duplicate: SUNAT ya tiene un comprobante con ese número, que puede ser
	// este mismo.
	Duplicate Class = "duplicate"
)

// Error es un envío o una consulta que no terminó en un CDR.
type Error struct {
	Class Class
	// Code es el código de SUNAT, o cero si no respondió uno.
	Code    int
	Message string
	Cause   error
}

func (e *Error) Error() string {
	if e.Code > 0 {
		return fmt.Sprintf("SUNAT %04d: %s", e.Code, e.Message)
	}
	if e.Cause != nil {
		return e.Message + ": " + e.Cause.Error()
	}
	return e.Message
}

func (e *Error) Unwrap() error { return e.Cause }

// Unavailable dice si la falla es del servicio y no del comprobante: sin
// conexión, sin respuesta o con un código de sistema de SUNAT. Sirve para dejar
// de insistir mientras dure.
func (e *Error) Unavailable() bool {
	switch {
	case e.Class == NotSent:
		return true
	case e.Class != Unknown:
		return false
	default:
		return e.Code == 0 || e.Code == 100 || e.Code == 109 || e.Code >= 130 && e.Code <= 138
	}
}

// ClassOf clasifica el error de un envío. Ante la duda es Unknown; sin error, es
// vacía.
func ClassOf(err error) Class {
	if err == nil {
		return ""
	}
	var e *Error
	if errors.As(err, &e) {
		return e.Class
	}
	return Unknown
}

const (
	alreadyVoided     = 1032
	alreadyRegistered = 1033
)

// credentialCodes son los códigos de autenticación. El 0109 no está: es una
// falla del servicio de autenticación de SUNAT, no de la credencial.
var credentialCodes = []int{101, 102, 103, 104, 105, 106, 111, 112, 113}

func classOfCode(code int) Class {
	switch {
	case code == alreadyRegistered:
		return Duplicate
	case code == alreadyVoided, code >= 2000 && code < 4000:
		return Refused
	case slices.Contains(credentialCodes, code):
		return Credentials
	default:
		return Unknown
	}
}
