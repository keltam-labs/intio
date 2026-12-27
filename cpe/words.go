package cpe

import (
	"fmt"
	"strings"

	"github.com/shopspring/decimal"
)

var (
	units = [...]string{
		"CERO", "UNO", "DOS", "TRES", "CUATRO", "CINCO", "SEIS", "SIETE", "OCHO", "NUEVE", "DIEZ", "ONCE", "DOCE",
		"TRECE", "CATORCE", "QUINCE", "DIECISÉIS", "DIECISIETE", "DIECIOCHO", "DIECINUEVE", "VEINTE", "VEINTIUNO",
		"VEINTIDÓS", "VEINTITRÉS", "VEINTICUATRO", "VEINTICINCO", "VEINTISÉIS", "VEINTISIETE", "VEINTIOCHO", "VEINTINUEVE",
	}
	tens     = [...]string{"", "", "", "TREINTA", "CUARENTA", "CINCUENTA", "SESENTA", "SETENTA", "OCHENTA", "NOVENTA"}
	hundreds = [...]string{
		"", "CIENTO", "DOSCIENTOS", "TRESCIENTOS", "CUATROCIENTOS", "QUINIENTOS", "SEISCIENTOS", "SETECIENTOS",
		"OCHOCIENTOS", "NOVECIENTOS",
	}
)

// inWords escribe un importe en letras, como «CIENTO DIECIOCHO CON 50/100
// SOLES».
func inWords(amount decimal.Decimal, currency Currency) string {
	cents := amount.Shift(2).Round(0).IntPart()
	return fmt.Sprintf("%s CON %02d/100 %s", numberInWords(cents/100), cents%100, currency.words())
}

func numberInWords(n int64) string {
	switch {
	case n < 30:
		return units[n]
	case n < 100:
		return join(tens[n/10], " Y ", n%10)
	case n == 100:
		return "CIEN"
	case n < 1000:
		return join(hundreds[n/100], " ", n%100)
	case n < 2000:
		return join("MIL", " ", n%1000)
	case n < 1_000_000:
		return join(short(numberInWords(n/1000))+" MIL", " ", n%1000)
	case n < 2_000_000:
		return join("UN MILLÓN", " ", n%1_000_000)
	default:
		return join(short(numberInWords(n/1_000_000))+" MILLONES", " ", n%1_000_000)
	}
}

func join(head, separator string, rest int64) string {
	if rest == 0 {
		return head
	}
	return head + separator + numberInWords(rest)
}

// short apocopa «UNO» delante de un sustantivo: VEINTIÚN MIL, TREINTA Y UN MIL.
func short(s string) string {
	if head, found := strings.CutSuffix(s, "VEINTIUNO"); found {
		return head + "VEINTIÚN"
	}
	if head, found := strings.CutSuffix(s, "UNO"); found {
		return head + "UN"
	}
	return s
}
