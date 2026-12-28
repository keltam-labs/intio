package cpe

import "slices"

// Type es el tipo de documento, del catálogo 01 de SUNAT.
type Type string

const (
	Factura    Type = "01"
	Boleta     Type = "03"
	CreditNote Type = "07"
	DebitNote  Type = "08"

	SenderWaybill  Type = "09" // guía de remisión del remitente
	CarrierWaybill Type = "31" // guía de remisión del transportista

	RetentionVoucher  Type = "20" // comprobante de retención
	PerceptionVoucher Type = "40" // comprobante de percepción
)

// Currency es la moneda, con su código ISO 4217.
type Currency string

const (
	PEN Currency = "PEN"
	USD Currency = "USD"
	EUR Currency = "EUR"
	GBP Currency = "GBP"
)

var currencyWords = map[Currency]string{PEN: "SOLES", USD: "DÓLARES AMERICANOS", EUR: "EUROS", GBP: "LIBRAS ESTERLINAS"}

func (c Currency) valid() bool { return currencyWords[c] != "" }

func (c Currency) words() string { return currencyWords[c] }

// Identity es el tipo de documento de identidad, del catálogo 06.
type Identity string

const (
	NoIdentity      Identity = "0" // sin RUC, no domiciliado
	DNI             Identity = "1"
	ForeignerCard   Identity = "4"
	RUC             Identity = "6"
	Passport        Identity = "7"
	DiplomaticCard  Identity = "A"
	ForeignID       Identity = "B" // documento del país de residencia, no domiciliado
	ForeignTaxID    Identity = "C" // TIN, persona natural
	ForeignEntityID Identity = "D" // IN, persona jurídica
	AndeanCard      Identity = "E" // tarjeta andina de migración
	TemporaryPermit Identity = "F" // permiso temporal de permanencia
	SafeConduct     Identity = "G" // salvoconducto
	WithoutDocument Identity = "-"
)

var identities = []Identity{
	NoIdentity, DNI, ForeignerCard, RUC, Passport, DiplomaticCard, ForeignID, ForeignTaxID, ForeignEntityID, AndeanCard,
	TemporaryPermit, SafeConduct, WithoutDocument,
}

// Affectation es la afectación al IGV de una línea, del catálogo 07.
type Affectation string

const (
	Taxed      Affectation = "10" // gravado, operación onerosa
	Exempt     Affectation = "20" // exonerado, operación onerosa
	Unaffected Affectation = "30" // inafecto, operación onerosa
	IVAP       Affectation = "17" // arroz pilado, gravado con el IVAP
	Export     Affectation = "40"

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
	Taxed, Exempt, Unaffected, IVAP, Export,
	FreePrize, FreeDonation, FreeWithdrawal, FreeAdvertising, FreeBonus, FreeToWorkers, FreeExempt,
	FreeUnaffected, UnaffectedPull, UnaffectedSample, UnaffectedUnion, UnaffectedPrize, UnaffectedAds, UnaffectedFree,
}

// Free dice si la afectación es siempre de una entrega gratuita. IVAP y Export
// no lo son: ahí lo dice Line.Free.
func (a Affectation) Free() bool {
	return a != Taxed && a != Exempt && a != Unaffected && a != IVAP && a != Export
}

func (a Affectation) valid() bool { return slices.Contains(affectations, a) }

// bearsIGV dice si la línea calcula IGV o IVAP, se cobre o no.
func (a Affectation) bearsIGV() bool { return len(a) == 2 && a[0] == '1' }

// Detracciones que llevan datos propios (catálogo 54).
const (
	FishingDetraction   = "004" // recursos hidrobiológicos
	CargoDetraction     = "027" // transporte de carga
	PassengerDetraction = "028" // transporte de pasajeros
)

// Operation es el tipo de operación de una venta, del catálogo 51. Vacío es la
// venta interna; el de una detracción o una percepción lo pone Intio.
type Operation string

const (
	ExportGoods           Operation = "0200"
	ExportServices        Operation = "0201" // prestados íntegramente en el país
	ExportLodging         Operation = "0202" // hospedaje a no domiciliados
	ExportShipping        Operation = "0203" // transporte de navieras
	ExportVesselServices  Operation = "0204" // a naves y aeronaves de bandera extranjera
	ExportTourPackage     Operation = "0205" // servicios de un paquete turístico
	ExportCargoServices   Operation = "0206" // complementarios al transporte de carga
	ExportEnergy          Operation = "0207" // energía a zonas especiales
	ExportServicesPartial Operation = "0208" // prestados en parte en el extranjero
	NonDomiciledSale      Operation = "0401" // a no domiciliados, sin ser exportación
	TaxFreeSale           Operation = "2106" // a turistas, tax free
)

func (o Operation) valid() bool {
	return o == "" || o.export() || o == NonDomiciledSale || o == TaxFreeSale
}

func (o Operation) export() bool {
	return len(o) == 4 && o >= ExportGoods && o <= ExportServicesPartial
}

// NewTerms es el motivo de la nota de crédito que solo corrige el monto pendiente
// o las fechas de pago.
const NewTerms = "13"

const (
	exportReason = "11"
	ivapReason   = "12"
)

// Motivos que admiten las notas (catálogos 09 y 10).
var (
	creditReasons = []string{"01", "02", "03", "04", "05", "06", "07", "08", "09", "10", exportReason, ivapReason, NewTerms}
	debitReasons  = []string{"01", "02", "03", exportReason, ivapReason}
)
