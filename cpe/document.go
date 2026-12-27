package cpe

import (
	"fmt"

	"github.com/shopspring/decimal"
)

// Document es un comprobante que Intio sabe emitir: *Invoice, *Note o
// *Waybill.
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
}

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

// Reference cita otro documento.
type Reference struct {
	Type   Type
	Number string // serie y número, como «T001-25»
}

// Invoice es una factura o una boleta.
type Invoice struct {
	Type      Type // Factura o Boleta
	Series    string
	Number    int
	IssueDate Date
	DueDate   Date // opcional
	Currency  Currency
	Customer  Customer
	Lines     []Line
	// IGVRate es la tasa del IGV en porcentaje; cero es 18.
	IGVRate decimal.Decimal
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
	Lines     []Line
	IGVRate   decimal.Decimal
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
