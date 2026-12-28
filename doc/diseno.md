# Diseño de Intio

Intio es una librería de Go para emitir comprobantes electrónicos peruanos directamente ante SUNAT. Arma el XML, lo firma con el
certificado de cada empresa, lo envía, sigue su resultado y se recupera sola cuando SUNAT no está disponible.

Estado: facturas, boletas, notas, retenciones, percepciones, bajas, guías y motor implementados. Módulo: `github.com/keltam-labs/intio`, con la
[Licencia de uso de Intio](../LICENSE).

## 1. Alcance

| Documento | Código | Canal | Fase |
|---|---|---|---|
| Factura, boleta | 01, 03 | SOAP `sendBill` | 1 |
| Nota de crédito y de débito | 07, 08 | SOAP `sendBill` | 1 |
| Comunicación de baja, resumen diario | RA, RC | SOAP `sendSummary` y `getStatus` | 3 |
| Guía de remisión remitente y transportista | 09, 31 | API REST con ticket | 4 |
| Comprobante de retención y de percepción | 20, 40 | SOAP `sendBill`, en su propio servicio | 6 |
| Reversión de retenciones y percepciones | RR | SOAP `sendSummary` y `getStatus`, en ese mismo servicio | 6 |

Facturas, boletas y notas cubren:

- Soles, dólares, euros y libras; al contado o al crédito con cuotas.
- Operaciones gravadas, exoneradas, inafectas, gratuitas, de exportación y con IVAP; ISC e ICBPER.
- Descuentos por línea, globales y al total, otros cargos y anticipos.
- Detracción, con los datos propios del transporte de carga y de los recursos hidrobiológicos; percepción y retención.
- Ventas a no domiciliados y a turistas, leyendas de la Amazonía, placa, orden de compra y guías relacionadas.
- Series de contingencia y notas por cambio de fechas de pago (motivo 13).

Quedan fuera: liquidación de compra, transbordo programado en las guías y PSE.

Intio no numera, no genera el PDF y no guarda credenciales: eso es del sistema que la integra. Para el PDF entrega los datos del QR
y los totales.

## 2. Principios

1. **Emitir no depende de que SUNAT responda.** `Submit` valida, firma y guarda. El envío va después.
2. **Se firma una sola vez.** Cada reintento manda los mismos bytes. Nunca se regenera el XML de un número ya firmado.
3. **Lo que no se sabe no se inventa.** Un corte después de enviar deja el documento en `uncertain`, no en `rejected`.
4. **Solo un CDR o un rechazo explícito de contenido cierran un documento.** Un código desconocido se trata como incierto.
5. **Una empresa no afecta a otra.** Una caída de SUNAT sí es común a todas.
6. **Un documento no cambia de ambiente.**
7. **Ningún secreto sale** en errores, eventos ni registros.

## 3. Paquetes

| Paquete | Contenido |
|---|---|
| `intio` | Motor: `Submit`, `Void`, `Get`, `Run`, estados, eventos e interfaces |
| `intio/cpe` | Los documentos, sus validaciones y sus totales |
| `intio/sunat` | Núcleo sin estado: XML, firma, ZIP, envío y lectura del CDR, para quien no quiera el motor |
| `intio/intiotest` | SUNAT simulada y pruebas de contrato para un `Store` propio |
| `intio/postgres` | `Store` sobre PostgreSQL, con el driver que elija el integrador |
| `cmd/intio-sim` | La SUNAT simulada como servidor, para un ambiente UAT |

## 4. API

```go
cliente, err := sunat.NewClient(sunat.Config{Environment: sunat.Production})

motor, err := intio.New(intio.Config{
	Client:    cliente,             // decide el ambiente: un motor tiene uno solo
	Companies: empresas,            // entrega certificado y credenciales cuando hacen falta
	Store:     postgres.New(db),
	OnEvent:   alRecibirUnEvento,   // al menos una vez; Event.ID permite descartar repetidos
})

registro, err := motor.Submit(ctx, empresaID, clave, documento) // firma y guarda; no llama a SUNAT
err = motor.Run(ctx)                                            // envía, averigua y recupera
```

Los tipos están en [`intio.go`](../intio.go) y el motor en [`engine.go`](../engine.go). Además de `Submit` y `Run`: `Void`, `Get`, `Find` (por tipo, serie y número), `LastVoid`, `Resolve`
(la decisión de una persona sobre un `review`), `Resume`, `Check`, `Health` y `Step`, una sola pasada para quien use un cron.

- **Transacciones:** con `postgres.WithTx`, `Submit` usa la transacción del integrador, para guardar la venta, su número y su documento
  juntos. `Submit` no hace llamadas a SUNAT, así que esa transacción es corta.
- **Totales:** Intio los calcula desde las líneas con decimales exactos. El integrador puede pasar el total que espera; si no
  coincide, `Submit` falla antes de firmar.
- **Unicidad:** ambiente, RUC, tipo, serie y número no se repiten, aunque cambie la clave. Vale también para un `expired`: se emite
  de nuevo con otro número.

## 5. Estados y recuperación

```text
queued ─► sending ─┬─► accepted
  ▲                ├─► rejected
  │                ├─► waiting ──► accepted | rejected
  │                ├─► uncertain ─► accepted | rejected | review
  └────────────────┴── (no llegó o no se registró)
queued ─► expired
```

| Lo que pasa | Resultado |
|---|---|
| CDR con código 0, o de 4000 en adelante | `accepted`; las observaciones quedan en `Observations` |
| CDR o fault de contenido (2000 a 3999) | `rejected`; el número no se reutiliza |
| La conexión nunca se abrió (DNS, conexión rechazada) | `queued`: es seguro reenviar |
| Timeout o corte después de escribir, HTTP 5xx, código desconocido | `uncertain` |
| El proceso murió en `sending` | Al vencer la reserva, `uncertain` |
| Usuario, clave o perfil incorrectos | `queued`, con la empresa en pausa una hora o hasta `Resume` |
| Fault 1033 (número ya registrado) tras un envío incierto | `uncertain`: se busca su CDR |
| Fault 1033 en el primer envío | `review`: ese número lo usó otro sistema |

**Salir de `uncertain`:**

- **Facturas y notas en producción:** se pide el CDR con `getStatusCdr`. Si existe, cierra el documento. Si SUNAT dice que no
  existe, se reenvía el mismo ZIP. Si no contesta, se espera.
- **Boletas:** el mismo camino, si `getStatusCdr` las admite (por confirmar); si no, reenvío del mismo ZIP.
- **Beta:** el WSDL de `billService` no ofrece `getStatusCdr`, así que se reenvía el mismo ZIP. Es seguro: beta acepta dos veces
  el mismo número.
- **Guías:** solo se consulta por ticket. Sin ticket, se reenvía el mismo ZIP; si SUNAT lo rechaza o responde que ya existe, pasa a `review`
  y nunca a `rejected`, porque la primera pudo ser válida.

## 6. SUNAT no disponible

- **Reintentos:** espera creciente con variación al azar, de 30 segundos a 15 minutos.
- **Cortacircuitos:** uno por servicio (facturas, consulta, guías). Tras varias fallas de infraestructura seguidas deja de enviar
  y prueba con un solo documento cada cierto tiempo. Los errores de credenciales no cuentan.
- **Al volver:** sale primero lo que vence antes. No hay todavía un tope por empresa: una con mucha cola puede demorar a las demás.
- **Ritmo:** los envíos se espacian. En beta, una ráfaga sin pausas recibe HTTP 401 en más de la mitad de los envíos; con 3
  segundos entre uno y otro, ninguno. Ese 401 no es una falla de credenciales. El ritmo de producción se mide en el piloto.
  `Config.Pace` lo ajusta: por omisión son 3 segundos por proceso, unos 1200 envíos por hora.
- **Ventanas de mantenimiento:** no se configuran. Intio no asume horarios de SUNAT; el cortacircuitos detecta la caída.

### Plazos

Se cuentan en hora de Lima.

| Envío | Plazo | Fuente |
|---|---|---|
| Factura y su nota | 3 días calendario desde el día siguiente a la emisión | R.S. 000048-2026, art. 12.1 |
| Baja de factura y su nota | 7 días calendario desde el día siguiente a la generación | Ídem, art. 14.1 |
| Baja de boleta y su nota, por resumen diario | 7 días calendario desde el día siguiente a la generación | Ídem, art. 14.2 |
| Envío de boleta | Por confirmar | |
| Guías | Por confirmar | |

Los artículos son los de la R.S. 097-2012 según la modifica la R.S. 000048-2026, vigente desde el 1 de enero de 2027. Ejemplo:
una factura del 5 de enero se puede enviar hasta el 8 de enero inclusive.

Un documento en `queued` que vence pasa a `expired` y no se envía. Uno en `uncertain` se sigue consultando
24 horas más, sin reenviarlo; si no aparece su constancia, pasa a `review`.
Antes de vencer se avisa con `deadline.at_risk`.

## 7. Bajas

- Facturas y sus notas van en una comunicación de baja (RA); boletas y las suyas, en un resumen diario (RC) con estado «anulado».
- Cada baja va en su propio archivo. SUNAT acepta o rechaza el archivo completo: así un comprobante no arrastra a otros.
- La baja es otro registro, con su propio estado y su ticket. El original pasa a `Voided` cuando SUNAT la acepta, en la misma
  transacción. Solo se da de baja un comprobante `accepted`, y no admite dos bajas a la vez.
- **Baja dudosa:** si se corta la respuesta, se pierde el ticket y no hay cómo consultarla. Se reenvía el mismo ZIP; si SUNAT lo
  rechaza, pasa a `review` y nunca a `rejected`, porque la primera pudo valer.
- El resumen no informa lo gratuito: beta rechaza los códigos 05, 06 y 07 (2256) y lo acepta sin ellos.
- El correlativo diario de RA y RC lo lleva Intio, desde un inicio configurable (`FirstVoid`): otro sistema pudo usar los primeros.
- Las guías no tienen baja en la API usada como referencia: se hace en SOL y se registra a mano.

### Guías de remisión

- Van por una API REST con dos direcciones: una da un token con el usuario SOL y las credenciales de la API (`ClientID` y `ClientSecret`),
  y la otra recibe el ZIP y da un ticket. El token se guarda en memoria y se renueva solo.
- Sus credenciales se pausan aparte (`PauseKey`): si fallan, las facturas siguen saliendo, y al revés.
- El QR no se conoce al firmar: SUNAT lo da en la constancia y queda en `Record.QR`.
- Una importación o exportación cita su DAM o DS, y cada bien, su número de serie en ella, salvo que se traslade completa.
- Los datos aduaneros, las autorizaciones especiales y la subcontratación solo se han contrastado con los XSD y el simulador.

### Retenciones y percepciones

- Usan los XSD propios de SUNAT (`Retention-1` y `Perception-1`), sobre UBL 2.0, y otro servicio: `WithholdingURL`.
- Los importes van en soles. Cada pago en otra moneda lleva su tipo de cambio.
- No tienen un plazo configurado, y su reversión tampoco.

## 8. Ambientes

| | `Simulated` | `Beta` | `Production` |
|---|---|---|---|
| Destino | `intio-sim` | SUNAT beta | SUNAT |
| Certificado | De prueba, generado | No exige uno registrado en SUNAT | El de la empresa |
| Facturas, boletas, notas, retenciones y percepciones | Sí | Sí | Sí |
| Bajas, resúmenes y reversiones | Sí | Sí, comprobado el 2026-12-27 | Sí |
| Guías | Sí | Sin dirección oficial conocida | Sí |
| Validez tributaria | No | No | Sí |

- El motor usa HTTP real también contra el simulador: el código que corre en UAT es el de producción.
- `Simulated` y `Beta` rechazan las direcciones de producción de SUNAT, y `Production`, las de prueba.
- Cada documento guarda su ambiente, y `Claim` solo entrega los del ambiente del motor.
- Para probar una empresa antes de activarla se crea un segundo motor en `Beta`, con el mismo `Store`.

**Qué valida beta** (comprobado el 2026-12-27): la firma (2335), el IGV con tolerancia de 1.00 (3291), las sumas (3279) y el
formato de los datos. No valida números repetidos, plazos ni usuario y clave: eso solo se ensaya en el simulador.

**Fallas que el simulador produce a pedido:** servicio caído, respuesta lenta, corte antes de recibir, corte después de recibir,
rechazo, observación, credenciales inválidas, número duplicado, ticket en proceso, ticket con error y CDR ilegible.

## 9. Seguridad

- Las credenciales se piden al usarlas y no se guardan. Los tipos que las llevan no las muestran al imprimirse.
- Solo HTTPS, salvo el simulador local, y sin seguir redirecciones.
- El lector del CDR limita tamaño y cantidad de entradas del ZIP y no procesa entidades externas.
- La bitácora anota operación, código, duración y tamaño; nunca el sobre SOAP.
- El repositorio no lleva certificados ni XML reales. Los RUC de los ejemplos son inventados o el de la propia SUNAT.

## 10. Eventos

`document.accepted`, `document.rejected`, `document.uncertain`, `document.expired`, `document.review`, `deadline.at_risk` y
`company.paused`; y los de una baja, `void.accepted`, `void.rejected`, `void.uncertain`, `void.expired` y `void.review`. Se guardan en la misma transacción que el cambio que avisan. La caída de un servicio se ve en `Health` y en la
bitácora; el vencimiento del certificado lo devuelve `Check`.

## 11. Fases

| Fase | Entrega | Hecho cuando |
|---|---|---|
| 1. Núcleo | `cpe` y `sunat` para facturas, boletas y notas; firma; CDR; simulador | Los XML pasan los XSD y otra implementación verifica la firma; beta acepta un caso de cada tipo |
| 2. Motor | Estados, `Run`, plazos, cortacircuitos, eventos, `postgres` | Cada falla de §8 termina en el estado de §5, con dos réplicas y matando el proceso en cada paso |
| 3. Bajas | RA, RC y `Void` | Probado en beta, si los admite |
| 4. Guías | 09 y 31 | Simulador, XSD y un piloto controlado (falta el piloto) |
| 5. Publicación | Licencia, guía, ejemplo, `v0.1.0` | Un proyecto nuevo emite contra el simulador siguiendo solo la guía |
| 6. Cobertura | Los demás casos de facturas, notas y guías; retención y percepción | Beta acepta un caso de cada uno; las guías, el simulador y los XSD |

El piloto de facturación puede empezar al terminar la fase 3.

## 12. Por confirmar

| Tema | Cómo |
|---|---|
| Códigos de `getStatusCdr` para «no existe», y si admite boletas, retenciones y percepciones | Manual del programador de SUNAT (su sitio bloquea descargas automáticas) |
| Clasificación de los faults 0100 a 1999, uno por uno | Catálogo de errores de SUNAT |
| Código de guía duplicada y API de pruebas de guías | Manual de servicios GRE y soporte de SUNAT |
| Plazo de envío de boletas, guías, retenciones, percepciones, reversiones y comprobantes de contingencia | Normas vigentes o contador |
| Si un documento firmado sigue siendo válido cuando el certificado vence antes del envío | SUNAT |
| Cómo probar usuario y Clave SOL sin emitir | En producción, con una consulta de CDR: beta acepta cualquier clave |
| Disponibilidad de la marca «Intio» | Indecopi |

## Fuentes

- [R.S. 000048-2026/SUNAT](https://www.sunat.gob.pe/legislacion/superin/2026/000048-2026.pdf) y
  [R.S. 000143-2026/SUNAT](https://busquedas.elperuano.pe/dispositivo/NL/2538547-1), que fija su vigencia.
- [Pautas del servicio beta](https://orientacion.sunat.gob.pe/node/729).
- WSDL de [`billService` beta](https://e-beta.sunat.gob.pe/ol-ti-itcpfegem-beta/billService?wsdl) y de
  [`billConsultService`](https://e-factura.sunat.gob.pe/ol-it-wsconscpegem/billConsultService?wsdl), leídos el 2026-12-27.
