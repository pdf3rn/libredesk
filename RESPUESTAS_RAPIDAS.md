# Respuestas rápidas

Las respuestas rápidas son mensajes guardados que el agente inserta en la respuesta escribiendo `/` y un atajo. Son las macros de siempre con más campos: atajo, categoría, bandejas, variables y archivos. Una macro puede seguir llevando acciones (asignar, etiquetar, cambiar estado), que se aplican al enviar la respuesta.

## Usarlas

- **`/` en la caja de respuesta.** Al principio de una línea o tras un espacio, `/` abre la lista. Escribir filtra por atajo, nombre, categoría o texto: primero el atajo exacto, luego los que empiezan igual y después las más usadas. Flechas para moverse, Intro o Tab para elegir, Esc para cerrar. Una `/` dentro de una palabra o un enlace no abre nada.
- **Al elegir una**, su texto sustituye a `/atajo` con las variables rellenas para la conversación, sus archivos se añaden a la respuesta y sus acciones quedan pendientes hasta el envío.
- **Ctrl+M** abre la paleta de macros como antes. Ahora también rellena variables y añade archivos. Ahí la macro sustituye todo el mensaje.
- **Notas privadas.** En una nota privada la lista muestra las macros marcadas como visibles al añadir notas.
- **Canal.** La lista avisa cuando los archivos de una respuesta no se pueden enviar por el canal: X solo admite texto, TikTok solo imágenes JPEG o PNG de hasta 3 MB, y WhatsApp tiene límites de tamaño por tipo de archivo.
- **WhatsApp con la ventana de 24 h cerrada.** La primera opción de la lista abre el selector de plantillas, que es lo único que WhatsApp admite hasta que el contacto vuelva a escribir.

## Crearlas

- **Administradores** (permiso `macros:manage`): en *Administración → Productividad → Macros y respuestas rápidas*. Pueden compartirlas con todos, con un equipo o con un agente, y limitarlas a algunas bandejas (vacío = todas).
- **Agentes:** en *Cuenta → Mis respuestas rápidas*, o con el botón *Guardar como respuesta rápida* de la caja de respuesta, que guarda el mensaje que están escribiendo. Solo las ve quien las crea, y no necesitan permisos de administración.

Campos:

| Campo | Notas |
| --- | --- |
| Atajo | De 2 a 25 letras minúsculas, cifras, `-` o `_`. Se puede escribir con `/` delante. No puede repetirse dentro del mismo ámbito: entre las compartidas con todos, dentro de un equipo o entre las de un agente. |
| Categoría | Texto libre de hasta 60 caracteres. Se muestra en la lista. |
| Bandejas | Si se eligen, la respuesta solo aparece en conversaciones de esas bandejas. |
| Archivos | Se suben con el botón *Añadir archivos*. Cada uso envía una copia, así que borrar o cambiar la respuesta no afecta a mensajes ya enviados. Los archivos quitados o de respuestas no guardadas se borran al día siguiente. |

## Variables

Se insertan con *Insertar variable* o escribiéndolas a mano:

| Variable | Valor |
| --- | --- |
| `{{contact.first_name}}`, `{{contact.last_name}}`, `{{contact.full_name}}` | Nombre del contacto |
| `{{contact.email}}`, `{{contact.phone}}`, `{{contact.country}}` | Datos del contacto |
| `{{contact.attr.CLAVE}}` | Atributo personalizado del contacto |
| `{{agent.first_name}}`, `{{agent.last_name}}`, `{{agent.full_name}}`, `{{agent.email}}` | El agente que responde |
| `{{conversation.reference_number}}`, `{{conversation.subject}}` | La conversación |
| `{{inbox.name}}` | La bandeja |
| `{{date}}`, `{{time}}` | Fecha y hora en la zona horaria de la app; con el idioma en inglés de EE. UU. el formato es mes/día y 12 h |

- **Valor por defecto:** `{{contact.first_name|cliente}}` escribe «cliente» si el contacto no tiene nombre. Un nombre que es un número de teléfono cuenta como vacío.
- **Sin valor:** si una variable queda vacía y no tiene valor por defecto, el agente ve un aviso con su nombre.
- **Desconocidas:** lo que no es una variable se deja tal cual y también se avisa.
- Los nombres de las campañas (`{{first_name}}`, `{{attr.CLAVE}}`) funcionan igual.

## Estadísticas, importación y exportación

En la lista de macros del administrador:

- **Estadísticas de uso:** usos de cada macro en un periodo (30 días por defecto, un año como máximo) y los agentes que más la usan. Se cuenta un uso cada vez que se inserta en una respuesta.
- **Exportar CSV:** las macros compartidas (no las personales de los agentes) con las columnas `name, shortcut, category, content, visibility, team, inboxes, visible_when`. Las listas van separadas por comas dentro de la celda.
- **Importar CSV:** el mismo formato. `name` y `content` son obligatorias. Una fila actualiza la macro compartida del mismo ámbito con su atajo o, si no lo tiene, con su nombre; si no hay ninguna, crea una nueva. El contenido puede ser texto (cada línea en blanco separa párrafos) o HTML. Equipos y bandejas se buscan por nombre.

## API y MCP

| Método | Ruta | Uso |
| --- | --- | --- |
| `GET` | `/api/v1/macros/search?q=&view=&inbox_id=` | Busca las macros que ve el agente |
| `GET` | `/api/v1/macros/mine` | Respuestas rápidas personales del agente |
| `POST` | `/api/v1/macros/{id}/render` | Rellena una macro para `{"conversation_uuid": "..."}`, copia sus archivos para la respuesta y cuenta el uso |
| `GET` | `/api/v1/macros/usage?from=AAAA-MM-DD&to=AAAA-MM-DD` | Estadísticas (requiere `macros:manage`) |
| `GET` | `/api/v1/macros/export` | CSV (requiere `macros:manage`) |
| `POST` | `/api/v1/macros/import` | CSV en el campo `file` (requiere `macros:manage`); el progreso en `/api/v1/macros/import/status` |

Crear, editar y borrar (`POST /api/v1/macros`, `PUT` y `DELETE /api/v1/macros/{id}`) ya no exigen `macros:manage`. Sin ese permiso, la macro se guarda siempre como personal del agente y solo puede cambiar o borrar las suyas. Ver una macro (`GET /api/v1/macros/{id}`) y listarlas (`GET /api/v1/macros`) solo devuelve las que el agente puede ver; antes las devolvía todas.

El endpoint `apply` ya no cuenta usos: los cuenta `render`. Si una integración aplicaba macros sin pasar por `render`, esos usos dejan de contarse.

Los asistentes de IA tienen `list_quick_replies` y `render_quick_reply` (ver [INTEGRACIONES.md](INTEGRACIONES.md)). `render_quick_reply` no envía nada ni cuenta usos: el texto se envía después con `send_reply`.
