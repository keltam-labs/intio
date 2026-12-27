# Guía de Intio

De cero a emitir en producción. Las reglas y sus motivos están en el [diseño](diseno.md).

## 1. Emite contra el simulador

```sh
mkdir prueba && cd prueba
go mod init example.com/prueba
go get github.com/keltam-labs/intio@latest
```

Copia [`examples/primera-factura/main.go`](../examples/primera-factura/main.go) en `main.go` y ejecútalo:

```sh
go mod tidy
go run .
```

```text
firmada: F001-1 queued
aviso: document.accepted F001-1
SUNAT respondió: accepted SIMULADO, sin validez tributaria: el comprobante F001-1 ha sido aceptado
```

No necesita certificado, base de datos ni internet.

## 2. Guarda en PostgreSQL

Cambia el `Store` en memoria por el de PostgreSQL. Usa el driver que ya tengas:

```go
db, err := sql.Open("postgres", url)
almacen := postgres.New(db)
err = almacen.Migrate(ctx)
```

Si llevas tus propias migraciones, copia `postgres.Schema` a una de ellas en vez de llamar a `Migrate`. Puedes ejecutar `Run` en
varios procesos con la misma base: cada comprobante lo toma uno solo.

Para guardar la venta y su comprobante juntos:

```go
registro, err := motor.Submit(postgres.WithTx(ctx, tx), empresaID, ventaID, factura)
```

Otra base necesita su propio `Store`; `intiotest.TestStore` comprueba que cumpla el contrato.

## 3. Entrega los datos de cada empresa

`Companies` recibe el identificador que pasas a `Submit` y devuelve la empresa. Intio lo llama cuando lo necesita y no guarda nada:

```go
Companies: intio.CompaniesFunc(func(ctx context.Context, id string) (sunat.Company, error) {
	e, err := leerEmpresa(ctx, id) // tuyo: guarda el .p12 y las claves cifrados
	if err != nil {
		return sunat.Company{}, err
	}
	key, certificate, err := sunat.LoadPKCS12(e.P12, e.ClaveP12)
	return sunat.Company{
		Issuer:      cpe.Issuer{RUC: e.RUC, Name: e.RazonSocial, Address: e.Direccion},
		Certificate: certificate, Key: key,
		SOLUser: e.UsuarioSOL, SOLPassword: sunat.Secret(e.ClaveSOL),
	}, err
})
```

`SOLUser` es un usuario SOL secundario, sin el RUC delante. `motor.Check(ctx, id)` comprueba que el certificado abra y dice cuándo vence.

## 4. Atiende los eventos

`OnEvent` puede recibir el mismo evento más de una vez, con el mismo `ID`. Si devuelve un error, se repite.

| Evento | Qué hacer |
|---|---|
| `document.accepted`, `void.accepted` | Marcar la venta |
| `document.rejected`, `document.expired` | Corregir y emitir con otro número |
| `void.rejected`, `void.expired` | El comprobante sigue vigente: corregir con una nota de crédito |
| `document.uncertain`, `void.uncertain` | Nada: el motor lo averigua |
| `document.review`, `void.review` | Una persona lo revisa en SUNAT y decide con `Resolve` |
| `deadline.at_risk` | Avisar: el plazo está por vencer |
| `company.paused` | Corregir el usuario o la clave SOL y llamar a `Resume` |

## 5. Ensaya las fallas

Levanta el simulador como servidor y apunta a él tu ambiente de pruebas, con `sunat.Simulated` y su dirección en `BillURL`:

```sh
go run github.com/keltam-labs/intio/cmd/intio-sim@latest -addr 127.0.0.1:8090
curl -d '{"kind":"down"}' http://127.0.0.1:8090/_sim/faults
```

`kind` puede ser `down`, `drop_before`, `drop_after`, `reject`, `reject_fault`, `observe`, `bad_credentials`, `duplicate`,
`unreadable_cdr`, `processing` o `slow`.

Después prueba con `sunat.Beta`: valida el XML y la firma como SUNAT, pero no los números repetidos, los plazos ni la clave SOL.

## 6. Pasa a producción

- [ ] El certificado digital de la empresa está vigente y registrado en SUNAT.
- [ ] El sistema de emisión de la empresa es «Del Contribuyente», sin OSE.
- [ ] El usuario SOL secundario tiene permiso para enviar comprobantes.
- [ ] La numeración continúa la que ya usaba la empresa: Intio no numera.
- [ ] Alguien recibe los avisos de `review`, `deadline.at_risk` y `company.paused`.
- [ ] `Environment` es `sunat.Production` solo en el servidor de producción.

Empieza con una empresa y pocos comprobantes.
