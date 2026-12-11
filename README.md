# Digital Banking Platform

Laboratorio independiente de portafolio, implementado desde cero en **Go** y JavaScript. Permite observar una transferencia ficticia, sus dos asientos y el efecto de volver a enviar la misma operación. No representa un banco ni se conecta a sistemas de pago.

## Pruébalo en dos minutos

Requisito: Go 1.26 o posterior. No hay dependencias externas, contenedores, cuentas, claves ni servicios que configurar.

```sh
go run .
```

1. Abre http://127.0.0.1:8080. La cuenta Corriente empieza con **USD 10.00** y Ahorro con **USD 0.00**.
2. Transfiere **250 centavos** de Corriente a Ahorro. El saldo pasa a **USD 7.50 / USD 2.50**, con un débito y un crédito en el historial.
3. Usa **Reintentar la misma operación**. Verás el mismo identificador y ningún movimiento adicional.

## Qué demuestra

- Importes enteros en centavos, sin coma flotante en la lógica del backend.
- Débito y crédito aplicados bajo un mismo bloqueo. Se valida el saldo antes de actualizar y el total ficticio no cambia.
- `POST /api/transfers` exige `Idempotency-Key`. La primera operación devuelve `201`; una repetición idéntica recupera el mismo resultado con `200`; reutilizar la clave con otro importe u origen devuelve `409`.
- `GET /api/ledger` devuelve el estado de ambas cuentas y el historial. La UI conserva el mismo cuerpo y clave cuando reintenta durante la sesión de la página.

## Verificación

```sh
go vet ./...
go test -race -cover ./...
```

Las pruebas ejercitan el servidor HTTP, saldos, conflictos de idempotencia, validación de entradas y concurrencia. Un caso envía 48 reintentos concurrentes con la misma clave y comprueba que se aplica un solo débito.

## Límites

Solo escucha en loopback. Es una simulación con dos cuentas ficticias y un máximo de 200 transferencias por sesión del servidor. Los saldos, el historial y las claves de idempotencia viven en memoria y se reinician al detener el proceso. No incluye autenticación, persistencia, aplicación móvil, base de datos, infraestructura productiva ni fondos reales.

## Laboratorio CloudOps sin AWS

Con Docker Engine, Compose v2, Bash, Git, OpenSSL, jq y GNU timeout, ejecuta
desde un clon:

```sh
bash labs/floci-rollback/run.sh
```

Se compilan dos imágenes a partir del mismo código confirmado en `HEAD`,
con identificadores distintos. La imagen sana sirve la interfaz y la API
en loopback. La prueba comprueba una transferencia ficticia (201) y su
reintento idempotente (200), con un solo débito y crédito. La candidata falla
de forma controlada por una configuración inválida del runtime Go.
El rollback restaura el ID exacto de la imagen anterior y comprueba que el
ledger vuelve a los saldos iniciales y que la clave anterior ya no existe:
en el nuevo proceso, una transferencia con esa misma clave se acepta como
nueva y su reintento se deduplica dentro de esa sesión.

El [workflow CloudOps Lab](.github/workflows/cloudops-lab.yml) repite el
ejercicio y comprueba tres marcadores sintéticos escritos y releídos en
CloudWatch Logs emulado por Floci 1.6.0. Solo contienen una fase y un ID de
imagen, sin saldos, importes ni datos personales. La red es interna, no hay
puertos publicados ni socket Docker en los contenedores. La descarga inicial
de imágenes depende de Internet; el laboratorio no usa cuenta, credenciales
ni servicios AWS reales. Al terminar retira sus contenedores, volúmenes e
imágenes de prueba. No demuestra persistencia de transacciones, rollback de
datos, recuperación financiera ni operación productiva.
