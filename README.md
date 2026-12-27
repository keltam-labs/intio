# Intio

Librería de Go para emitir comprobantes electrónicos peruanos directamente ante SUNAT: arma el XML UBL 2.1, lo firma con el
certificado de la empresa, lo envía y lee la constancia (CDR).

Emite facturas, boletas y notas de crédito y de débito. El motor con cola, reintentos y plazos, las bajas y las guías de remisión
están en el [diseño](doc/diseno.md).

## Uso

```go
key, certificate, err := sunat.LoadPKCS12(p12, clave)

empresa := sunat.Company{
	Issuer:      cpe.Issuer{RUC: "20000000001", Name: "MI EMPRESA S.A.C.", Address: "AV. UNO 123"},
	Certificate: certificate,
	Key:         key,
	SOLUser:     "USUARIO1",
	SOLPassword: sunat.Secret(claveSOL),
}

factura := &cpe.Invoice{
	Type: cpe.Factura, Series: "F001", Number: 1, IssueDate: cpe.DateOf(time.Now()), Currency: cpe.PEN,
	Customer: cpe.Customer{Identity: cpe.RUC, Number: "20131312955", Name: "CLIENTE"},
	Lines: []cpe.Line{{
		Description: "Aceite 1 L", Quantity: decimal.NewFromInt(10), UnitPrice: decimal.NewFromInt(15), Affectation: cpe.Taxed,
	}},
}

firmado, err := sunat.Prepare(factura, empresa) // valida, calcula, firma y comprime

cliente, err := sunat.NewClient(sunat.Config{Environment: sunat.Beta})
cdr, err := cliente.SendBill(ctx, empresa, firmado)
```

**Guarda `firmado` antes de enviarlo.** Si el envío falla, `sunat.ClassOf(err)` dice qué se sabe:

| Clase | Qué hacer |
|---|---|
| `NotSent` | Reenviar el mismo `firmado` |
| `Unknown` | No es un rechazo: consultar con `GetStatusCDR` antes de reenviar el mismo `firmado` |
| `Duplicate` | SUNAT ya tiene ese número, quizá este mismo comprobante: consultar |
| `Refused` | Rechazado: corregir y emitir con otro número |
| `Credentials` | Corregir el usuario o la clave SOL y reenviar |

## Ambientes

`Config.Environment` es obligatorio y un cliente tiene uno solo: `Simulated`, `Beta` o `Production`. `intio-sim` es una SUNAT
simulada que falla a pedido:

```sh
go run ./cmd/intio-sim -addr 127.0.0.1:8090
curl -d '{"kind":"drop_after"}' http://127.0.0.1:8090/_sim/faults   # el próximo envío se registra y se corta
```

En pruebas de Go, `intiotest.NewServer()` levanta el mismo simulador.

## Desarrollo

```sh
gofmt -l . && go vet ./... && go test ./...
INTIO_UBL_XSD=<carpeta xsd de UBL 2.1> go test ./sunat -run TestExternal   # XSD oficiales y firma con el JDK
INTIO_BETA=1 go test ./sunat -run TestBeta                                 # envía a la beta de SUNAT, ~45 s
```
