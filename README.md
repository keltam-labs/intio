<h1 align="center"><img src="site/src/assets/intio-hero.png" alt="Intio" width="200"></h1>

# Intio

Librería de Go para emitir comprobantes electrónicos peruanos directamente ante SUNAT: arma el XML UBL 2.1, lo firma con el
certificado de la empresa, lo envía y lee la constancia (CDR).

Emite facturas, boletas, notas de crédito y de débito, y comprobantes de retención y de percepción, y se ocupa de lo que pasa cuando SUNAT no responde: cola, reintentos,
envíos cortados, plazos y bajas. También emite guías de remisión de remitente y de transportista. El [diseño](doc/diseno.md) explica cada decisión.

```sh
go get github.com/keltam-labs/intio
```

**Documentación:** <https://docs.keltam.com/intio/>

Empieza por la [guía](doc/guia.md): emite una factura contra una SUNAT simulada en un minuto y sigue hasta producción.

> **Versión 0.x.** Probada contra el simulador y la beta de SUNAT; todavía no en producción. Una versión menor puede traer cambios
> incompatibles.

## El motor

```go
cliente, err := sunat.NewClient(sunat.Config{Environment: sunat.Production})

almacen := postgres.New(db) // *sql.DB, con el driver que ya uses
err = almacen.Migrate(ctx)  // o copia postgres.Schema a tus migraciones

motor, err := intio.New(intio.Config{
	Client: cliente,
	Store:  almacen,
	Companies: intio.CompaniesFunc(func(ctx context.Context, id string) (sunat.Company, error) {
		return leerEmpresa(ctx, id) // certificado y clave SOL; Intio no los guarda
	}),
	OnEvent: func(ctx context.Context, e intio.Event) error {
		return actualizarVenta(ctx, e) // puede repetirse, con el mismo e.ID
	},
})

go motor.Run(ctx) // en uno o varios procesos

registro, err := motor.Submit(ctx, "empresa-1", "venta-981", factura)
```

`Submit` valida, firma y guarda; no espera a SUNAT. Repetirlo con la misma clave devuelve el mismo comprobante. Para guardar la
venta y su comprobante juntos, pásale `postgres.WithTx(ctx, tx)`.

| Estado | Significa |
|---|---|
| `queued`, `sending` | Por enviar |
| `waiting` | Solo en una baja o una guía: SUNAT la está procesando y el motor vuelve a preguntar solo |
| `uncertain` | Salió y no se sabe si llegó; el motor lo averigua |
| `accepted` | Aceptado; `CDR` y `Observations` tienen la respuesta |
| `rejected` | Rechazado: se corrige y se emite con otro número |
| `expired` | Venció el plazo sin que SUNAT lo recibiera |
| `review` | Lo decide una persona, con `Resolve` |

`registro.QR` y `registro.Digest` sirven para la representación impresa desde el primer momento.

### Bajas

```go
baja, err := motor.Void(ctx, "empresa-1", "baja-981", registro.ID, "ERROR EN EL RUC")
```

Intio elige comunicación de baja, resumen diario o reversión según el comprobante. Hay 7 días calendario desde la emisión. La baja tiene su
propio estado y sus eventos (`void.accepted`, `void.rejected`…); al aceptarse, el comprobante queda con `Voided`. Si otro sistema
también envía bajas de la misma empresa, usa `Config.FirstVoid` para no repetir correlativos.

**Ritmo.** SUNAT rechaza ráfagas, así que cada proceso llama como máximo cada 3 segundos: unos 1200 comprobantes por hora.
`Config.Pace` lo cambia.

## Sin motor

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

Olvida todo al terminar; con `-data sim.jsonl` recuerda lo registrado. La imagen `ghcr.io/keltam-labs/intio-sim` lo trae listo para un
ambiente de pruebas: escucha en el puerto 8090 y no debe quedar expuesto a internet, porque su control no pide clave.

En pruebas de Go, `intiotest.NewServer()` levanta el mismo simulador.

## Desarrollo

```sh
gofmt -l . && go vet ./... && go test ./...
INTIO_UBL_XSD=<carpeta xsd de UBL 2.1> go test ./sunat -run TestExternal   # XSD oficiales y firma con el JDK
INTIO_POSTGRES_URL=postgres://… go test .                                  # motor sobre PostgreSQL
INTIO_BETA=1 go test ./sunat -run TestBeta                                 # envía a la beta de SUNAT, ~5 min
```

## Licencia

Intio es software propietario con el código fuente disponible; no es open source. Lo que permite la [licencia](LICENSE):

- **Sí:** usarlo gratis, también con fines comerciales, dentro de tus productos, y venderlos o distribuirlos.
- **No:** modificar Intio, ni venderlo u ofrecerlo como un producto que en lo sustancial sea el mismo Intio, con su nombre o con otro.

Contacto: hello@keltam.com. Intio no pertenece a SUNAT ni tiene su respaldo.
