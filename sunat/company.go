package sunat

import (
	"crypto"
	"crypto/rsa"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"software.sslmate.com/src/go-pkcs12"

	"github.com/keltam-labs/intio/cpe"
)

// Secret es un texto que no se muestra al imprimirlo, registrarlo ni
// convertirlo a JSON.
type Secret string

const hidden = "[oculto]"

func (Secret) String() string               { return hidden }
func (Secret) GoString() string             { return hidden }
func (Secret) LogValue() slog.Value         { return slog.StringValue(hidden) }
func (Secret) MarshalText() ([]byte, error) { return []byte(hidden), nil }

// Company es la empresa que emite, con lo que hace falta para firmar y enviar.
type Company struct {
	cpe.Issuer
	Certificate *x509.Certificate
	// Key firma: la clave de un .p12, un KMS o un HSM. Debe ser RSA.
	Key crypto.Signer `json:"-"`
	// SOLUser es el usuario secundario, sin el RUC delante.
	SOLUser     string
	SOLPassword Secret
	// ClientID y ClientSecret son las credenciales de la API de guías, que cada
	// empresa genera en el portal SOL. Solo hacen falta para emitir guías.
	ClientID     string
	ClientSecret Secret
}

// LoadPKCS12 abre un certificado .p12 o .pfx.
func LoadPKCS12(data []byte, password string) (crypto.Signer, *x509.Certificate, error) {
	key, certificate, _, err := pkcs12.DecodeChain(data, password)
	if err != nil {
		return nil, nil, fmt.Errorf("abrir el certificado: %w", err)
	}
	signer, ok := key.(crypto.Signer)
	if !ok {
		return nil, nil, errors.New("abrir el certificado: su clave no sirve para firmar")
	}
	return signer, certificate, nil
}

// CheckCertificate comprueba que el certificado y su clave sirvan para firmar en
// at.
func (c Company) CheckCertificate(at time.Time) error {
	if _, err := c.signingKey(); err != nil {
		return err
	}
	if at.Before(c.Certificate.NotBefore) || at.After(c.Certificate.NotAfter) {
		return fmt.Errorf("el certificado vale del %s al %s", cpe.DateOf(c.Certificate.NotBefore), cpe.DateOf(c.Certificate.NotAfter))
	}
	return nil
}

func (c Company) signingKey() (*rsa.PublicKey, error) {
	if c.Certificate == nil || c.Key == nil {
		return nil, errors.New("falta el certificado o su clave")
	}
	public, ok := c.Key.Public().(*rsa.PublicKey)
	if !ok {
		return nil, errors.New("la clave del certificado debe ser RSA")
	}
	if !public.Equal(c.Certificate.PublicKey) {
		return nil, errors.New("la clave no corresponde al certificado")
	}
	return public, nil
}

// String identifica a la empresa sin mostrar su clave ni sus credenciales.
func (c Company) String() string { return c.RUC + " " + c.Name }

// GoString evita que %#v muestre la clave.
func (c Company) GoString() string { return "sunat.Company(" + c.String() + ")" }
