package cpe

import (
	"fmt"

	"github.com/shopspring/decimal"
)

// Document es un comprobante que Intio sabe emitir: *Invoice, *Note,
// *Waybill o *Withholding.
type Document interface {
	// ID identifica el comprobante dentro de la empresa.
	ID() ID
	// Calculate valida el documento y calcula sus importes. Si algo falta o no
	// cuadra, el error es de tipo Errors.
	Calculate() (Totals, error)
}

// ID es el tipo, la serie y el número de un comprobante.
type ID struct {
	Type   Type
	Series string
	Number int
}

// String es la serie y el número, como «F001-1532».
func (id ID) String() string { return fmt.Sprintf("%s-%d", id.Series, id.Number) }

// Issuer es la empresa que emite.
type Issuer struct {
	RUC       string
	Name      string // razón social
	TradeName string // nombre comercial, opcional
	Address   string
	Ubigeo    string // opcional
	// Establishment es el código del establecimiento anexo; vacío es «0000»,
	// el domicilio fiscal.
	Establishment string
}

// Customer es el adquirente.
type Customer struct {
	Identity Identity
	Number   string
	Name     string
	Address  string // opcional
	Country  string // ISO 3166-1 de dos letras, opcional
}

// Line es un bien o servicio.
type Line struct {
	Code        string // código propio, opcional
	SUNATCode   string // código de producto SUNAT, opcional
	Description string
	Unit        string // catálogo 03; vacío es NIU (unidad)
	Quantity    decimal.Decimal

	// Se indica uno de los dos: UnitPrice incluye el IGV y conserva el importe
	// que paga el cliente; UnitValue no lo incluye. En una línea gratuita solo
	// vale UnitValue, su valor referencial.
	UnitPrice decimal.Decimal
	UnitValue decimal.Decimal

	// Discount es el descuento de toda la línea, en los mismos términos que el
	// precio: con IGV si se indicó UnitPrice y sin IGV si se indicó UnitValue.
	Discount decimal.Decimal

	Affectation Affectation
	// Free indica que una línea Export o IVAP se entrega gratis. Las demás
	// entregas gratuitas tienen su propia Affectation.
	Free bool
	// ISC es el impuesto selectivo al consumo, opcional. UnitPrice lo incluye y
	// UnitValue no.
	ISC *ISC
	// BagTax es el impuesto a las bolsas de plástico (ICBPER) por cada una. Se
	// cobra aparte: ni UnitPrice ni UnitValue lo incluyen.
	BagTax decimal.Decimal
	// Plate es la placa del vehículo al que se destina el bien, opcional.
	Plate string

	// Fishing es obligatorio si la factura lleva la detracción de recursos
	// hidrobiológicos.
	Fishing *Fishing
	// Cargo es obligatorio si la factura lleva la detracción del transporte de
	// carga.
	Cargo *Cargo
}

// Cargo son los datos del transporte de carga sujeto a detracción. Los valores
// referenciales van siempre en soles.
type Cargo struct {
	Origin, Destination Place
	Trip                string // detalle del viaje
	ServiceValue        decimal.Decimal
	EffectiveLoadValue  decimal.Decimal
	NominalLoadValue    decimal.Decimal
	// Leg detalla el tramo y el vehículo, opcional.
	Leg *CargoLeg
}

// CargoLeg es el detalle del tramo y del vehículo de un transporte de carga.
type CargoLeg struct {
	Origin, Destination string // ubigeos
	Description         string
	EffectiveLoadValue  decimal.Decimal
	NominalLoadValue    decimal.Decimal
	// Configuration es la configuración vehicular, como «T3S3».
	Configuration string
	// NominalLoad y EffectiveLoad son la carga útil y la efectiva, en toneladas.
	NominalLoad, EffectiveLoad decimal.Decimal
	ValuePerTon                decimal.Decimal
	EmptyReturn                bool // se aplicó el factor de retorno al vacío
}

// Fishing son los datos de la venta de recursos hidrobiológicos.
type Fishing struct {
	VesselPlate, VesselName string
	Species                 string
	LandingPlace            string
	LandingDate             Date
	Tons                    decimal.Decimal
}

// ISC es el impuesto selectivo al consumo de una línea.
type ISC struct {
	System ISCSystem
	// Rate es la tasa en porcentaje, en ISCByValue e ISCByRetailPrice.
	Rate decimal.Decimal
	// Amount es el monto fijo por unidad, en ISCFixed.
	Amount decimal.Decimal
	// RetailBase es la base por unidad en ISCByRetailPrice: el precio de venta al
	// público sugerido, ya multiplicado por el factor de ley.
	RetailBase decimal.Decimal
}

// ISCSystem es el sistema de cálculo del ISC, del catálogo 08.
type ISCSystem string

const (
	ISCByValue       ISCSystem = "01"
	ISCFixed         ISCSystem = "02"
	ISCByRetailPrice ISCSystem = "03"
)

// Place es un punto de partida o de llegada.
type Place struct{ Ubigeo, Address string }

// Installment es una cuota de una venta al crédito.
type Installment struct {
	Due    Date
	Amount decimal.Decimal
}

// Detraction es la detracción (SPOT) de una factura.
type Detraction struct {
	Code    string // catálogo 54
	Percent decimal.Decimal
	Account string // cuenta de detracciones del emisor en el Banco de la Nación
	Means   string // catálogo 59; vacío es 001, depósito en cuenta
	// ExchangeRate lleva el importe a soles cuando la factura es en dólares.
	ExchangeRate decimal.Decimal
}

// Prepayment es un anticipo ya facturado que esta factura o boleta descuenta.
type Prepayment struct {
	Document ID // la factura o boleta del anticipo
	// Amount es lo que se pagó, con IGV.
	Amount decimal.Decimal
	// Affectation es la de las líneas que descuenta: Taxed, Exempt o Unaffected.
	Affectation Affectation
}

// Perception es la percepción del IGV que se cobra junto con la venta.
type Perception struct {
	Regime PerceptionRegime
	// ExchangeRate lleva el importe a soles cuando la venta no es en soles.
	ExchangeRate decimal.Decimal
}

// PerceptionRegime es el régimen de percepción, del catálogo 22.
type PerceptionRegime string

const (
	InternalSalePerception PerceptionRegime = "01" // 2 %
	FuelPerception         PerceptionRegime = "02" // 1 %
	SpecialRatePerception  PerceptionRegime = "03" // 0.5 %, a otro agente de percepción
)

// Rate es la tasa del régimen en porcentaje, o cero si no existe.
func (r PerceptionRegime) Rate() decimal.Decimal {
	switch r {
	case InternalSalePerception:
		return decimal.NewFromInt(2)
	case FuelPerception:
		return decimal.NewFromInt(1)
	case SpecialRatePerception:
		return decimal.New(5, -1)
	}
	return decimal.Zero
}

// Reference cita otro documento.
type Reference struct {
	Type   Type
	Number string // serie y número, como «T001-25»
}

// Invoice es una factura o una boleta.
type Invoice struct {
	Type Type // Factura o Boleta
	// Series empieza con F o B. Un comprobante que se emitió en contingencia
	// lleva la suya, como «0001».
	Series    string
	Number    int
	IssueDate Date
	DueDate   Date // opcional
	Currency  Currency
	Operation Operation
	Customer  Customer
	Lines     []Line
	// IGVRate es la tasa del IGV en porcentaje; cero es 18.
	IGVRate decimal.Decimal
	// Discount es un descuento global sin IGV: baja la base gravada.
	Discount decimal.Decimal
	// FinalDiscount y Charge se aplican al total, sin cambiar los impuestos.
	FinalDiscount, Charge decimal.Decimal
	Prepayments           []Prepayment
	Perception            *Perception
	// RetentionRate informa que el cliente, agente de retención, retiene ese
	// porcentaje: 3 o 6. No cambia el total.
	RetentionRate decimal.Decimal
	// UseCountry es el país donde se usa el servicio, obligatorio en
	// ExportServices y ExportServicesPartial.
	UseCountry string
	// JungleGoods y JungleServices agregan la leyenda de la Amazonía: bienes que
	// se consumen ahí o servicios que se prestan ahí.
	JungleGoods, JungleServices bool
	// Installments hace que la factura sea al crédito. Sin cuotas es al contado.
	Installments []Installment
	Detraction   *Detraction
	// PurchaseOrder es la orden de compra o de servicio del cliente.
	PurchaseOrder string
	Waybills      []Reference
	Notes         []string
	// ExpectedTotal, si no es cero, debe coincidir con el total calculado.
	ExpectedTotal decimal.Decimal
}

// ID identifica la factura o boleta.
func (i *Invoice) ID() ID { return ID{i.Type, i.Series, i.Number} }

// Note es una nota de crédito o de débito sobre una factura o boleta.
type Note struct {
	Type      Type // CreditNote o DebitNote
	Series    string
	Number    int
	IssueDate Date
	Currency  Currency
	Customer  Customer
	// Lines va vacío si ReasonCode es NewTerms: esa nota no tiene importes.
	Lines   []Line
	IGVRate decimal.Decimal
	// Charge es como en Invoice. SUNAT no admite un descuento global en una nota:
	// las líneas llevan su importe ya descontado.
	Charge decimal.Decimal
	// Installments son las cuotas corregidas, solo con NewTerms.
	Installments []Installment
	// Affected es el comprobante que la nota modifica.
	Affected ID
	// ReasonCode es del catálogo 09 en una nota de crédito y del 10 en una de
	// débito.
	ReasonCode    string
	Reason        string
	Notes         []string
	ExpectedTotal decimal.Decimal
}

// ID identifica la nota.
func (n *Note) ID() ID { return ID{n.Type, n.Series, n.Number} }

// Contingency dice si es un comprobante que se emitió en contingencia.
func (i *Invoice) Contingency() bool { return contingency.MatchString(i.Series) }

// Contingency dice si es una nota que se emitió en contingencia.
func (n *Note) Contingency() bool { return contingency.MatchString(n.Series) }
