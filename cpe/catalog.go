package cpe

import "slices"

// Type es el tipo de documento, del catálogo 01 de SUNAT.
type Type string

const (
	Factura    Type = "01"
	Boleta     Type = "03"
	CreditNote Type = "07"
	DebitNote  Type = "08"

	// SenderWaybill y CarrierWaybill solo se citan desde una factura o boleta.
	SenderWaybill  Type = "09"
	CarrierWaybill Type = "31"
)

// Currency es la moneda, con su código ISO 4217.
type Currency string

const (
	PEN Currency = "PEN"
	USD Currency = "USD"
)

func (c Currency) words() string {
	if c == USD {
		return "DÓLARES AMERICANOS"
	}
	return "SOLES"
}

// Identity es el tipo de documento de identidad, del catálogo 06.
type Identity string

const (
	NoIdentity      Identity = "0" // sin RUC, no domiciliado
	DNI             Identity = "1"
	ForeignerCard   Identity = "4"
	RUC             Identity = "6"
	Passport        Identity = "7"
	DiplomaticCard  Identity = "A"
	WithoutDocument Identity = "-"
)

var identities = []Identity{NoIdentity, DNI, ForeignerCard, RUC, Passport, DiplomaticCard, WithoutDocument}

// Affectation es la afectación al IGV de una línea, del catálogo 07.
type Affectation string

const (
	Taxed      Affectation = "10" // gravado, operación onerosa
	Exempt     Affectation = "20" // exonerado, operación onerosa
	Unaffected Affectation = "30" // inafecto, operación onerosa

	FreePrize        Affectation = "11" // gravado, retiro por premio
	FreeDonation     Affectation = "12" // gravado, retiro por donación
	FreeWithdrawal   Affectation = "13" // gravado, retiro
	FreeAdvertising  Affectation = "14" // gravado, retiro por publicidad
	FreeBonus        Affectation = "15" // gravado, bonificaciones
	FreeToWorkers    Affectation = "16" // gravado, retiro por entrega a trabajadores
	FreeExempt       Affectation = "21" // exonerado, transferencia gratuita
	FreeUnaffected   Affectation = "31" // inafecto, retiro por bonificación
	UnaffectedPull   Affectation = "32" // inafecto, retiro
	UnaffectedSample Affectation = "33" // inafecto, retiro por muestras médicas
	UnaffectedUnion  Affectation = "34" // inafecto, retiro por convenio colectivo
	UnaffectedPrize  Affectation = "35" // inafecto, retiro por premio
	UnaffectedAds    Affectation = "36" // inafecto, retiro por publicidad
	UnaffectedFree   Affectation = "37" // inafecto, transferencia gratuita
)

var affectations = []Affectation{
	Taxed, Exempt, Unaffected,
	FreePrize, FreeDonation, FreeWithdrawal, FreeAdvertising, FreeBonus, FreeToWorkers, FreeExempt,
	FreeUnaffected, UnaffectedPull, UnaffectedSample, UnaffectedUnion, UnaffectedPrize, UnaffectedAds, UnaffectedFree,
}

// Free dice si la línea se entrega gratis: informa un valor, pero no se cobra.
func (a Affectation) Free() bool {
	return a != Taxed && a != Exempt && a != Unaffected
}

func (a Affectation) valid() bool { return slices.Contains(affectations, a) }

// bearsIGV dice si la línea calcula IGV, se cobre o no.
func (a Affectation) bearsIGV() bool { return len(a) == 2 && a[0] == '1' }

// CargoDetraction es el código del transporte de carga en el catálogo 54.
const CargoDetraction = "027"

// Motivos que admiten las notas (catálogos 09 y 10). Quedan fuera los de
// exportación, IVAP y cambio de fechas de pago.
var (
	creditReasons = []string{"01", "02", "03", "04", "05", "06", "07", "08", "09", "10"}
	debitReasons  = []string{"01", "02", "03"}
)
