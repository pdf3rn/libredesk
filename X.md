# Canal X en Libredesk

Esta copia de libredesk añade un canal **X** genérico: cualquier cuenta de X, con la app de desarrollador de quien instala Libredesk. Los clientes escriben por mensaje directo a la cuenta y los agentes contestan desde la bandeja.

## Antes de nada: costes y requisitos

- **X cobra por uso.** Tu app de desarrollador paga cada mensaje recibido y enviado, a los precios vigentes de X; el consumo se ve en la consola de desarrolladores. Libredesk no añade ningún coste.
- **X Chat cifrado.** Desde el 1 de enero de 2027 X solo entrega mensajes directos por **X Chat** (cifrado de extremo a extremo; la API de DMs sin cifrar se retira el 31/12/2026). La cuenta tiene que tener X Chat configurado con un **PIN** en la app de X. Libredesk guarda las claves de chat de la cuenta, cifradas, para leer y responder.
- **App de desarrollador** con OAuth 2.0 activado (tipo *aplicación web*) y la URL de retorno que muestra el formulario registrada en la app.
- **URL pública HTTPS sin puerto** como URL raíz de la app (Ajustes → General): X entrega los mensajes por webhook y comprueba la URL con un CRC antes de aceptarla.
- **Solo texto.** Los adjuntos y los chats de grupo no se admiten: un mensaje con archivos llega con la nota `[attachment]` y las respuestas con archivos se rechazan antes de enviarse.
- **Compilación con cgo.** El cifrado lo hace el SDK oficial de X (Chat XDK), una librería de Rust. La imagen de `Dockerfile.build` ya lo incluye. Un binario compilado con `CGO_ENABLED=0` (como `make build`) funciona igual para el resto de canales, pero el formulario de X avisa de que esa compilación no incluye X y no deja crear la bandeja.

Estos avisos aparecen también en el formulario de la bandeja.

## Configurar la bandeja

1. Admin → Bandejas → Nueva bandeja → **X**. Rellena el *client ID* y el *client secret* de OAuth 2.0 y el *bearer token* de la app (página *Keys and tokens* de la consola). Copia la URL de retorno que muestra el formulario en la configuración OAuth de la app.
2. Al crearla se abre la página de edición con tres pasos:
   1. **Conectar la cuenta.** Te lleva a X para iniciar sesión con la cuenta que atiende a los clientes y autorizar (OAuth 2.0 con PKCE; permisos `dm.read dm.write tweet.read users.read media offline.access`). Los tokens se renuevan solos antes de caducar; si X deja de aceptarlos, la bandeja se marca para volver a conectar.
   2. **Desbloquear las claves de X Chat.** Escribe una vez el PIN de X Chat: Libredesk recupera las claves de la copia de seguridad de X (Juicebox), comprueba que son las registradas para la cuenta y descarta el PIN. X solo permite unos pocos intentos fallidos. Alternativa: pegar las claves exportadas (base64).
   3. **Empezar a recibir.** Registra el webhook `https://<tu-dominio>/webhooks/x/<id>` (X hace el CRC con el *client secret*) y suscribe la cuenta al evento `chat.received`.

Editar el formulario después solo cambia las credenciales de la app; la conexión, las claves y el webhook se mantienen. Si cambias de app (otro *client ID*), hay que volver a conectar la cuenta.

## Qué hace

- Cada mensaje entrante se comprueba por su firma (`X-Twitter-Webhooks-Signature-OAuth2`, HMAC-SHA256 con el *client secret*), se guarda en la cola de entrada (Redis) y se procesa en segundo plano, con reintentos.
- Se descifra con las claves de la cuenta. El contacto se crea con el nombre y el @usuario de X; los mensajes repetidos se descartan por su id.
- Las respuestas se convierten de HTML a texto (negritas como `*texto*`), se cifran y se envían. Si la conversación aún no tiene clave (el agente escribe primero a alguien que mandó una solicitud de mensaje), Libredesk acepta la solicitud y crea la clave. Si X avisa de que la clave cambió, se recupera y se reintenta una vez. A quien no recibe mensajes cifrados se le envía en claro cuando X lo permite.
- Secretos (client secret, bearer token, tokens de la cuenta y claves de chat) cifrados en la base de datos y ocultos en la interfaz.

## Compilar

Con Docker (recomendado):

```sh
docker compose -f docker-compose.build.yml up -d --build
```

En el host (Linux, amd64 o arm64; necesita `gcc` y `llvm-objcopy`, paquete `llvm`):

```sh
make build-xchat
```

`scripts/xchat-sdk.sh` copia el Chat XDK fuera de la caché de módulos y quita a sus librerías las secciones de bitcode de LLVM, que Go se niega a enlazar (`disallowed LTO section .llvmbc`). Después la compilación usa esa copia mediante un `go.work`. En Alpine añade `XCHAT_TAGS=musl`.

### Binario precompilado (docker-compose.prebuilt.yml)

`docker-compose.prebuilt.yml` usa `alpine` (musl), donde no arranca un binario cgo compilado en un host con glibc. Para usar X con ese método:

- cambia la imagen a una con glibc igual o más nueva que la del host, por ejemplo `debian:trixie-slim`;
- monta los certificados del host: `- /etc/ssl/certs:/etc/ssl/certs:ro`.

## Probar sin X

`internal/inbox/channel/xchat/xfake` es un servidor falso de la API de X con cifrado real (OAuth, claves, CRC, webhooks, mensajes). Para probarlo de punta a punta:

```sh
scripts/xchat-sdk.sh
GOWORK=~/.cache/libredesk-xchat/go.work go run -tags xchat ./internal/inbox/channel/xchat/xfake/xfakeserver
```

y en `config.toml`:

```toml
[x]
api_url = "http://127.0.0.1:19504"
authorize_url = "http://127.0.0.1:19504/authorize"
```

Con `api_url` apuntando a otro servidor no hace falta URL pública. `POST /_test/customer?from=2000&name=Ana&username=ana&text=Hola` simula un cliente que escribe, y `GET /_test/sent?to=2000` devuelve lo que ese cliente descifró.

Tests: `go test ./...` cubre lo que no necesita el SDK. Con el SDK:

```sh
scripts/xchat-sdk.sh && GOWORK=~/.cache/libredesk-xchat/go.work go test -tags xchat ./cmd/ ./internal/inbox/channel/xchat/...
```
