# Canal TikTok en Libredesk

Esta copia de libredesk añade un canal **TikTok** genérico: cualquier cuenta de empresa de TikTok, con la app de desarrollador de quien instala Libredesk. Los clientes escriben por mensaje directo a la cuenta y los agentes contestan desde la bandeja, con la **API de Business Messaging** de TikTok.

> Las páginas de referencia de TikTok se generan en el navegador y no se pudieron consultar al escribir este canal. Los endpoints, campos y la firma del webhook siguen lo que coinciden en indicar las integraciones públicas de la API. Antes de usarlo en producción, prueba con una cuenta real y revisa los registros (`tiktok`) si algo no llega.

## Antes de nada: requisitos

- **Cuenta de empresa.** Una cuenta Business de TikTok con acceso avanzado, o una cuenta de empresa verificada. El titular debe ser mayor de 18 años.
- **Regiones.** TikTok no ofrece mensajes directos por la API a cuentas registradas en el Espacio Económico Europeo, Suiza o el Reino Unido. Los mensajes de usuarios de esas regiones llegan con otro evento (`im_receive_msg_eu`) y Libredesk los ignora con un aviso en el registro.
- **App de desarrollador** con la API de Business Messaging, los permisos `message.list.read`, `message.list.send` y `user.account.type`, y la **revisión de seguridad y privacidad de datos** de TikTok aprobada. Puede tardar semanas.
- **Solo responder.** El cliente escribe primero. Las respuestas se permiten durante **48 horas** desde su último mensaje, con un número limitado de mensajes por conversación. El cuadro de respuesta muestra el tiempo que queda.
- **Contenido.** Texto (hasta 6000 caracteres; los textos más largos se envían en varias partes) e imágenes **JPEG o PNG de hasta 3 MB**. Otros archivos se rechazan antes de enviar.
- **URL pública HTTPS** como URL raíz de la app (Ajustes → General): TikTok entrega los mensajes por webhook.

Estos avisos aparecen también en el formulario de la bandeja.

## Configurar la bandeja

1. Admin → Bandejas → Nueva bandeja → **TikTok**. Rellena el *client key* y el *client secret* de la app y el **enlace de autorización** que genera el portal de desarrolladores para que las cuentas autoricen la app. Libredesk añade al enlace su propio `state` y `redirect_uri`.
2. En el portal de TikTok:
   - registra la **URL de redirección** que muestra el formulario (`https://<tu-dominio>/api/v1/inboxes/tiktok/callback`);
   - suscribe el webhook **DIRECT_MESSAGE** de la app a la **URL del webhook** (`https://<tu-dominio>/webhooks/tiktok`).
3. Al crear la bandeja se abre su página de edición. Pulsa **Conectar cuenta de TikTok**, inicia sesión con la cuenta que atiende a los clientes y autoriza. Libredesk guarda los tokens y el nombre de la cuenta.

Una misma app puede atender varias cuentas: crea una bandeja por cuenta con la misma app. TikTok envía los mensajes de todas al mismo webhook y Libredesk lleva cada uno a la bandeja de su cuenta.

Editar el formulario después solo cambia las credenciales de la app y el enlace; la conexión se mantiene. Si cambias de app (otro *client key*), hay que volver a conectar la cuenta.

## Qué hace

- Cada entrega se comprueba por su firma (`Tiktok-Signature: t=…,s=…`, HMAC-SHA256 con el *client secret* sobre `t.cuerpo`, con 5 minutos de margen), se guarda en la cola de entrada (Redis) y se procesa en segundo plano, con reintentos.
- El contacto se crea con el nombre que manda TikTok; su identificador en el canal es la conversación de TikTok, que es adonde van las respuestas. Los mensajes repetidos se descartan por su id.
- Las fotos y vídeos del cliente se descargan como adjuntos. Stickers, emojis y publicaciones compartidas llegan como texto con su enlace. Los ecos de los mensajes que la cuenta envía desde la app de TikTok no se guardan.
- Las respuestas se convierten de HTML a texto (negritas como `*texto*`). Las imágenes se suben a TikTok y se envían después del texto.
- El token de acceso dura un día y se renueva solo antes de caducar, bajo bloqueo para que dos nodos no lo renueven a la vez. Si TikTok rechaza la renovación (el token de renovación dura un año), la bandeja se marca para volver a conectar.
- Si TikTok limita los envíos, la respuesta se reintenta pasados 5 minutos.
- Secretos (client secret y tokens) cifrados en la base de datos y ocultos en la interfaz.

## Probar sin TikTok

`internal/inbox/channel/tiktok/tkfake` es un servidor falso de la API (autorización, tokens, perfil, envío, subida y descarga de imágenes, entregas firmadas):

```sh
go run ./internal/inbox/channel/tiktok/tkfake/tkfakeserver -hook http://localhost:9000/webhooks/tiktok
```

y en `config.toml`:

```toml
[tiktok]
api_url = "http://127.0.0.1:19505/open_api/v1.3"
```

Usa `http://127.0.0.1:19505/authorize` como enlace de autorización y `tt-client` / `tt-secret` como credenciales. Con `api_url` apuntando a otro servidor no hace falta URL pública. `POST /_test/customer?conversation=c1&user=u1&name=Ana&text=Hola` simula un cliente que escribe (añade `&image=1` para una foto) y `GET /_test/sent?conversation=c1` devuelve lo que recibió TikTok.

Tests: `go test ./internal/inbox/channel/tiktok/... ./cmd/ -run TikTok`.
