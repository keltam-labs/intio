# Diseño de Intio

Intio es una librería de Go para emitir comprobantes electrónicos peruanos directamente ante SUNAT. Arma el XML, lo firma con el
certificado de cada empresa, lo envía, sigue su resultado y se recupera sola cuando SUNAT no está disponible.

Estado: fase 1 (núcleo) implementada; el motor es la fase 2. Módulo: `github.com/keltam-labs/intio`. Repo público, con la «Licencia de uso de Intio» (el texto de la de
netman, adaptado).

## 1. Alcance

| Documento | Código | Canal | Fase |
|---|---|---|---|
| Factura, boleta | 01, 03 | SOAP `sendBill` | 1 |
| Nota de crédito y de débito | 07, 08 | SOAP `sendBill` | 1 |
| Comunicación de baja, resumen diario | RA, RC | SOAP `sendSummary` y `getStatus` | 3 |
| Guía de remisión remitente y transportista | 09, 31 | API REST con ticket | 4 |

En facturas y boletas, la primera versión cubre: soles y dólares, operaciones gravadas, exoneradas, inafectas y gratuitas,
descuentos por línea, venta al crédito con cuotas, detracción (también la de transporte de carga, con sus valores referenciales), orden de
compra y guías relacionadas.

Quedan fuera por ahora: descuentos globales, notas por cambio de fechas de pago (motivo 13), anticipos, exportación, percepción, retención, ICBPER, liquidación de compra y PSE.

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
| `intio/postgres` | `Store` sobre PostgreSQL; módulo aparte, para no imponer el driver |
| `cmd/intio-sim` | La SUNAT simulada como servidor, para un ambiente UAT |

## 4. API

```go
package intio

import (
	"context"
	"crypto"
	"crypto/x509"
	"time"
)

type Environment string

const (
	Simulated  Environment = "simulated"
	Beta       Environment = "beta"
	Production Environment = "production"
)

// Config tiene un solo ambiente. No hay valor por omisión: vacío es un error.
type Config struct {
	Environment Environment
	Issuers     Issuers
	Store       Store
	// Endpoints reemplaza las direcciones del ambiente. Es obligatorio en Simulated.
	Endpoints Endpoints
	// OnEvent recibe cada evento al menos una vez; Event.ID permite descartar repetidos.
	OnEvent func(context.Context, Event) error
}

type Endpoints struct{ Bill, Consult, WaybillAuth, WaybillAPI string }

// Issuers entrega los datos de una empresa cuando hacen falta. Intio no los guarda.
type Issuers interface {
	Issuer(ctx context.Context, id string) (Issuer, error)
}

type Issuer struct {
	RUC, Name, Address, Ubigeo string
	Certificate                *x509.Certificate
	Key                        crypto.Signer // un .p12 abierto, un KMS o un HSM
	SOLUser, SOLPassword       string
	WaybillClientID            string
	WaybillClientSecret        string
}

// Document es cpe.Document: *cpe.Invoice (factura o boleta), *cpe.Note (nota de crédito o de débito) y, en la fase 4, las guías.
type Document interface{ Validate() error }

type State string

const (
	Queued    State = "queued"    // firmado, por enviar
	Sending   State = "sending"   // un proceso lo está enviando
	Waiting   State = "waiting"   // SUNAT dio un ticket
	Uncertain State = "uncertain" // no se sabe si SUNAT lo recibió
	Accepted  State = "accepted"  // CDR aceptado, con o sin observaciones
	Rejected  State = "rejected"  // rechazo explícito
	Expired   State = "expired"   // venció el plazo sin enviarse
	Review    State = "review"    // necesita a una persona
)

type Record struct {
	ID, IssuerID, Key, Number string
	Environment               Environment
	State                     State
	Voided                    bool
	Code, Message             string
	Observations              []string
	Digest, QR, Ticket        string
	SignedXML, CDR            []byte
	Deadline                  time.Time // cero si no tiene plazo
	NextAttempt               time.Time
	Attempts                  int
}

type Event struct {
	ID     string
	Type   string
	Record Record
}

type Engine interface {
	// Submit es idempotente por empresa y clave. La misma clave con otro contenido es un error.
	Submit(ctx context.Context, issuerID, key string, doc Document) (Record, error)
	// Void elige comunicación de baja o resumen diario según el documento.
	Void(ctx context.Context, issuerID, key, recordID, reason string) (Record, error)
	Get(ctx context.Context, issuerID, recordID string) (Record, error)
	// Resolve cierra un documento en Review con la decisión de una persona.
	Resolve(ctx context.Context, issuerID, recordID string, to State, note string) (Record, error)
	// Check prueba el certificado y las credenciales de una empresa sin emitir.
	Check(ctx context.Context, issuerID string) error
	// Run envía, consulta y recupera hasta que ctx termina. Admite varias réplicas.
	Run(ctx context.Context) error
}

// Store guarda los documentos. Claim entrega cada uno a un solo proceso hasta que vence su reserva.
type Store interface {
	Insert(ctx context.Context, r Record) (saved Record, created bool, err error)
	Find(ctx context.Context, issuerID, recordID string) (Record, error)
	Claim(ctx context.Context, env Environment, now time.Time, lease time.Duration, limit int) ([]Claimed, error)
	// Save guarda el cambio y sus eventos juntos, y falla si la reserva ya no es vigente.
	Save(ctx context.Context, c Claimed, events []Event) error
	PendingEvents(ctx context.Context, env Environment, limit int) ([]Event, error)
	Delivered(ctx context.Context, eventID string) error
}

type Claimed struct {
	Record Record
	Lease  string
}
```

- **Transacciones:** `intio/postgres` puede usar la transacción del integrador, para guardar la venta, su número y su documento
  juntos. `Submit` no hace llamadas a SUNAT, así que esa transacción es corta.
- **Totales:** Intio los calcula desde las líneas con decimales exactos. El integrador puede pasar el total que espera; si no
  coincide, `Submit` falla antes de firmar.
- **Unicidad:** ambiente, RUC, tipo, serie y número no se repiten, aunque cambie la clave.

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
| Usuario, clave o perfil incorrectos | `queued`, con la empresa en pausa hasta que `Check` pase |
| Fault 1033 (número ya registrado) tras un envío incierto | `uncertain`: se busca su CDR |
| Fault 1033 en el primer envío | `review`: ese número lo usó otro sistema |

**Salir de `uncertain`:**

- **Facturas y notas en producción:** se pide el CDR con `getStatusCdr`. Si existe, cierra el documento. Si SUNAT dice que no
  existe, se reenvía el mismo ZIP. Si no contesta, se espera.
- **Boletas:** el mismo camino, si `getStatusCdr` las admite (por confirmar); si no, reenvío del mismo ZIP.
- **Beta:** el WSDL de `billService` no ofrece `getStatusCdr`, así que se reenvía el mismo ZIP. Es seguro: beta acepta dos veces
  el mismo número.
- **Guías:** solo se consulta por ticket. Sin ticket, se reenvía el mismo ZIP; si SUNAT responde que ya existe, pasa a `review`
  y nunca a `rejected`, porque la primera pudo ser válida.

## 6. SUNAT no disponible

- **Reintentos:** espera creciente con variación al azar, de 30 segundos a 15 minutos.
- **Cortacircuitos:** uno por servicio (facturas, consulta, guías). Tras varias fallas de infraestructura seguidas deja de enviar
  y prueba con un solo documento cada cierto tiempo. Los errores de credenciales no cuentan.
- **Al volver:** sale primero lo que vence antes, con un tope de envíos simultáneos por empresa.
- **Ritmo:** los envíos se espacian. En beta, una ráfaga sin pausas recibe HTTP 401 en más de la mitad de los envíos; con 3
  segundos entre uno y otro, ninguno. Ese 401 no es una falla de credenciales. El ritmo de producción se mide en el piloto.
- **Ventanas de mantenimiento:** opcionales. Intio no asume horarios de SUNAT; el cortacircuitos detecta la caída.

### Plazos

Se cuentan en hora de Lima y viven en una tabla con fecha de vigencia.

| Envío | Plazo | Fuente |
|---|---|---|
| Factura y su nota | 3 días calendario desde el día siguiente a la emisión | R.S. 000048-2026, art. 12.1 |
| Baja de factura y su nota | 7 días calendario desde el día siguiente a la generación | Ídem, art. 14.1 |
| Baja de boleta y su nota, por resumen diario | 7 días calendario desde el día siguiente a la generación | Ídem, art. 14.2 |
| Envío de boleta | Por confirmar | |
| Guías | Por confirmar | |

Los artículos son los de la R.S. 097-2012 según la modifica la R.S. 000048-2026, vigente desde el 1 de enero de 2027. Ejemplo:
una factura del 5 de enero se puede enviar hasta el 8 de enero inclusive.

Un documento en `queued` que vence pasa a `expired` y no se envía. Uno en `uncertain` se sigue consultando, pero ya no se reenvía.
Antes de vencer se avisa con `deadline.at_risk`.

## 7. Bajas

- La comunicación de baja agrupa solo documentos generados el mismo día.
- La baja es otro documento, con su propio estado. El original pasa a `Voided` cuando SUNAT la acepta.
- El correlativo diario de RA y RC lo lleva Intio, desde un inicio configurable por empresa: otro sistema pudo usar los primeros.
- Las guías no tienen baja en la API usada como referencia: se hace en SOL y se registra a mano.

## 8. Ambientes

| | `Simulated` | `Beta` | `Production` |
|---|---|---|---|
| Destino | `intio-sim` | SUNAT beta | SUNAT |
| Certificado | De prueba, generado | No exige uno registrado en SUNAT | El de la empresa |
| Facturas, boletas y notas | Sí | Sí | Sí |
| Bajas y resúmenes | Sí | El WSDL tiene `sendSummary`; la página de SUNAT no los menciona | Sí |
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
- El repositorio no lleva RUC, certificados ni XML reales.

## 10. Eventos

`document.accepted`, `document.rejected`, `document.uncertain`, `document.expired`, `document.review`, `document.voided`,
`deadline.at_risk`, `issuer.paused`, `issuer.resumed`, `certificate.expiring`, `service.down`, `service.up`.

## 11. Fases

| Fase | Entrega | Hecho cuando | Ejecutor |
|---|---|---|---|
| 1. Núcleo | `cpe` y `sunat` para facturas, boletas y notas; firma; CDR; simulador | Los XML pasan los XSD y otra implementación verifica la firma; beta acepta un caso de cada tipo | claude |
| 2. Motor | Estados, `Run`, plazos, cortacircuitos, eventos, `postgres` | Cada falla de §8 termina en el estado de §5, con dos réplicas y matando el proceso en cada paso | claude |
| 3. Bajas | RA, RC y `Void` | Probado en beta, si los admite | claude |
| 4. Guías | 09 y 31 | Simulador y un piloto controlado | claude |
| 5. Publicación | Licencia, guía, ejemplo, `v0.1.0` | Un proyecto nuevo emite contra el simulador siguiendo solo la guía | claude |

El piloto de facturación puede empezar al terminar la fase 3.

## 12. Por confirmar

| Tema | Cómo |
|---|---|
| Códigos de `getStatusCdr` para «no existe», y si admite boletas | Manual del programador de SUNAT (su sitio bloquea descargas automáticas) |
| Clasificación de los faults 0100 a 1999, uno por uno | Catálogo de errores de SUNAT |
| Código de guía duplicada y API de pruebas de guías | Manual de servicios GRE y soporte de SUNAT |
| Plazo de envío de boletas y de guías | Normas vigentes o contador |
| Si un documento firmado sigue siendo válido cuando el certificado vence antes del envío | SUNAT |
| Cómo probar usuario y Clave SOL sin emitir | En producción, con una consulta de CDR: beta acepta cualquier clave |
| Disponibilidad de la marca «Intio» | Indecopi |

## Fuentes

- [R.S. 000048-2026/SUNAT](https://www.sunat.gob.pe/legislacion/superin/2026/000048-2026.pdf) y
  [R.S. 000143-2026/SUNAT](https://busquedas.elperuano.pe/dispositivo/NL/2538547-1), que fija su vigencia.
- [Pautas del servicio beta](https://orientacion.sunat.gob.pe/node/729).
- WSDL de [`billService` beta](https://e-beta.sunat.gob.pe/ol-ti-itcpfegem-beta/billService?wsdl) y de
  [`billConsultService`](https://e-factura.sunat.gob.pe/ol-it-wsconscpegem/billConsultService?wsdl), leídos el 2026-12-27.
