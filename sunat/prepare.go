package sunat

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/keltam-labs/intio/cpe"
	"github.com/keltam-labs/intio/internal/xmlw"
)

// Signed es un comprobante firmado, listo para enviar. Guárdalo antes de
// enviarlo: un reintento debe mandar este mismo ZIP.
type Signed struct {
	ID     cpe.ID
	RUC    string
	Totals cpe.Totals
	XML    []byte
	ZIP    []byte
	Digest string // resumen de la firma, para la representación impresa
	QR     string // contenido del código QR
}

// Name es el nombre del archivo, sin extensión: «20000000001-01-F001-1».
func (s Signed) Name() string { return fileName(s.RUC, s.ID) }

func fileName(ruc string, id cpe.ID) string { return fmt.Sprintf("%s-%s-%s", ruc, id.Type, id) }

// now se reemplaza en las pruebas.
var now = time.Now

// Prepare valida el documento, calcula sus importes, arma el XML, lo firma y lo
// comprime.
func Prepare(document cpe.Document, company Company) (Signed, error) {
	if err := company.Issuer.Validate(); err != nil {
		return Signed{}, err
	}
	if company.Certificate != nil {
		if at := now(); at.Before(company.Certificate.NotBefore) || at.After(company.Certificate.NotAfter) {
			return Signed{}, fmt.Errorf("el certificado vale del %s al %s",
				cpe.DateOf(company.Certificate.NotBefore), cpe.DateOf(company.Certificate.NotAfter))
		}
	}
	var (
		root     *xmlw.Node
		shape    form
		totals   cpe.Totals
		issued   cpe.Date
		customer cpe.Customer
		err      error
	)
	switch d := document.(type) {
	case *cpe.Invoice:
		if d == nil {
			return Signed{}, errors.New("el documento es nil")
		}
		if totals, err = d.Calculate(); err == nil {
			root, shape = invoiceXML(d, totals, company.Issuer)
		}
		issued, customer = d.IssueDate, d.Customer
	case *cpe.Note:
		if d == nil {
			return Signed{}, errors.New("el documento es nil")
		}
		if totals, err = d.Calculate(); err == nil {
			root, shape = noteXML(d, totals, company.Issuer)
		}
		issued, customer = d.IssueDate, d.Customer
	default:
		return Signed{}, fmt.Errorf("documento %T no admitido", document)
	}
	if err != nil {
		return Signed{}, err
	}

	signed := Signed{ID: document.ID(), RUC: company.RUC, Totals: totals}
	if signed.XML, signed.Digest, err = sign(root, ublNamespaces(shape.root), company); err != nil {
		return Signed{}, err
	}
	if signed.ZIP, err = compress(signed.Name()+".xml", signed.XML); err != nil {
		return Signed{}, err
	}
	signed.QR = strings.Join([]string{
		company.RUC, string(signed.ID.Type), signed.ID.Series, strconv.Itoa(signed.ID.Number),
		totals.IGV.StringFixed(2), totals.Total.StringFixed(2), issued.String(),
		string(customer.Identity), customer.Number, signed.Digest,
	}, "|") + "|"
	return signed, nil
}

func compress(name string, content []byte) ([]byte, error) {
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	entry, err := w.Create(name)
	if err == nil {
		_, err = entry.Write(content)
	}
	if err = errors.Join(err, w.Close()); err != nil {
		return nil, fmt.Errorf("comprimir: %w", err)
	}
	return b.Bytes(), nil
}
