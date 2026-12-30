# Requisitos — Presupuestos de proyectos y usuarios

Estado: borrador para revisión.
Alcance: asignar presupuestos en USD a proyectos y a usuarios, aplicar el descuento en cada generación y registrar la trazabilidad completa.

## 1. Objetivo

Permitir que un proyecto o un usuario tenga un presupuesto en USD. Cada generación de video o imagen descuenta del presupuesto correspondiente. El sistema registra quién gastó, en qué proyecto, con qué costo y con qué regla. El historial no se borra y se puede auditar.

## 2. Glosario

- **Proyecto**: el registro `events` del sistema (evento → programa → pieza → generación).
- **Presupuesto**: fondo en USD con un monto original y movimientos de saldo.
- **Tipo de asignación**: proyecto o usuario. Se fija al crear y no se cambia.
- **Movimiento**: fila del historial de un presupuesto. Nunca se edita ni se borra, solo se agregan filas. La única excepción es el campo de costo real, que se corrige en el backfill.
- **Saldo**: no es un campo guardado. Se calcula: `(monto + sobregiro habilitado) + suma de movimientos con signo` (entradas positivas, salidas negativas).
- **Descuento (cargo)**: consumo de una generación contra un presupuesto.
- **Reserva**: monto retenido del saldo antes de llamar al proveedor.
- **Captura**: confirmación del descuento real cuando termina la generación.
- **Sobregiro**: margen extra permitido sobre el monto del presupuesto.
- **Modalidad**: las que descuentan son video e imagen. Texto no descuenta.

## 3. Decisiones adoptadas

| Punto | Regla |
|---|---|
| Moneda | USD. |
| Modalidades que descuentan | Solo video e imagen. Texto nunca descuenta. Se configuran con toggles: video, imagen (o ambas). |
| Modalidad no cubierta | La generación funciona normal, sin descuento. No se bloquea. |
| Prioridad | Presupuesto de proyecto primero. El presupuesto del usuario nunca se usa mientras el proyecto tenga un presupuesto activo asignado. |
| Presupuesto de usuario | Se usa solo si el proyecto no tiene presupuesto activo asignado. |
| Tope de sobregiro | Sobre el valor con el que se creó el saldo actual. Solo aplica a generaciones de video e imagen. |
| Editabilidad | Se pueden cambiar el monto, el porcentaje de sobregiro, el campo transferible y los toggles de video e imagen. El tipo de asignación no cambia. El nuevo monto + sobregiro debe quedar por encima del saldo disponible actual. |
| Tope mínimo | Se permite generar si después del débito queda al menos $3 de saldo. |
| Sin campo de saldo | El saldo se calcula desde el historial. |
| Correcciones | Solo por movimiento de ajuste auditado. |
| Vencimiento | Fecha opcional. Sin fecha = sin vencimiento. Vencido bloquea video e imagen. El creador puede cambiar o quitar la fecha. No genera alertas. |
| Desactivar | Un presupuesto se puede desactivar y reactivar. Un presupuesto desactivado no cuenta como presupuesto del proyecto. |
| Creación de proyecto | El selector de presupuesto al crear un proyecto lista solo presupuestos activos y sin asignación a ningún dueño. Permite elegir uno o crear uno nuevo en una modal. El presupuesto creado o elegido queda asignado a ese proyecto al crearlo. |
| Presupuesto sin dueño | Se puede crear un presupuesto sin dueño para asignarlo después. Mientras no tiene dueño no se usa para generar. |
| SMTP | Un solo SMTP global desde el compose del backend para todos los tenants. El SMTP por tenant se evalúa más adelante. |
| Gestión | Toda la gestión de presupuestos vive en `admin/...`. |
| Clonar | La tabla de presupuestos tiene acción "Clonar" que abre el formulario de creación con los datos de ese presupuesto. |

## 4. Actores

- **Usuario** (nivel 3): genera contenido. Ve el presupuesto aplicado a su generación.
- **Creador del presupuesto**: usuario que creó el presupuesto. Recibe el correo cuando se sobrepasa el límite. Puede cambiar o quitar el vencimiento.
- **Admin** (nivel ≤ 2): gestiona presupuestos en `admin/...`: crea, edita configuración permitida, recarga, transfiere, clona, desactiva y corrige movimientos.
- **Sistema**: reserva, captura, devuelve, ajusta y envía avisos.

## 5. Modelo de datos (conceptual)

Tablas nuevas en el esquema del tenant, migración `00017`:

1. **`budgets`**
   - `id`, `owner_type` (`project` | `user`, nullable mientras no tiene dueño), `owner_id` (event_id o user_id, nullable mientras no tiene dueño)
   - `amount_usd` (monto actual; base del sobregiro)
   - `currency` (fijo `USD`)
   - `transferable` (bool; editable)
   - `overspend_enabled` (bool), `overspend_cap_pct` (numérico entre 0 y 100, sobre `amount_usd`)
   - `expires_at` (nullable; editable)
   - `applies_to_video` (bool), `applies_to_image` (bool) — al menos uno activo
   - `active` (bool)
   - `created_by`, `created_at`, `updated_by`, `updated_at`
   - Sin campo `balance_usd`: el saldo se calcula.
   - Regla: `owner_type` y `owner_id` se pueden llenar una sola vez (asignación) y no cambian después. Un presupuesto sin dueño no se usa para generar y no recibe débitos.

2. **`budget_movements`** (contabilidad de solo inserción)
   - `id`, `budget_id`, `kind` (`allocation`, `transfer_out`, `transfer_in`, `debit`, `capture`, `refund`, `adjustment`)
   - `amount_usd` (con signo)
   - `estimated_usd` (costo estimado de la generación)
   - `real_usd` (costo real; se corrige en el backfill)
   - `actor_user_id` (siempre obligatorio; también en presupuestos de proyecto)
   - `project_id` (opcional; obligatorio en débitos de generación)
   - `task_id`, `generation_log_id` (opcionales)
   - `related_budget_id` (presupuesto origen/destino en transferencias)
   - `reason` (texto; obligatorio en ajustes y cambios de configuración)
   - `created_at`
   - No se permite UPDATE ni DELETE, salvo corregir `real_usd` en el backfill.

3. **`generation_budget_charges`**
   - `id`, `budget_id`, `generation_log_id`, `task_id` (único por `task_id` y `budget_id`)
   - `estimated_usd`, `real_usd`, `charged_usd`, `status` (`reserved`, `captured`, `refunded`, `released`)
   - `created_at`, `updated_at`

4. **`budget_alert_rules`** y **`budget_alert_state`**
   - Regla: `threshold_pct` (umbral en porcentaje del saldo respecto de `amount_usd`) y `channel` (nombre o id de un canal de `notify`; vacío = todos los canales habilitados del tenant).
   - Estado: evita avisos duplicados por umbral y presupuesto.

## 6. Reglas de negocio

### RN-01 Tipo de asignación inmutable
Al crear el presupuesto se elige `project`, `user` o sin dueño. Una vez dado de alta, el tipo y el dueño no se pueden cambiar; un presupuesto sin dueño se puede asignar una sola vez a un proyecto o usuario. Un intento de cambio devuelve error de validación. Un dueño no puede tener más de un presupuesto activo a la vez: el índice único parcial lo impide y la API devuelve error; para reasignar hay que desactivar el activo actual. Un presupuesto sin dueño se asigna desde la edición en admin (campos de dueño habilitados solo mientras no tiene dueño) o al crear el proyecto. El monto, el sobregiro, la transferibilidad y los toggles de modalidad sí se pueden cambiar; cada cambio queda registrado con actor y motivo. Si la petición no trae motivo, se registra un motivo automático que indica los campos cambiados. Un presupuesto sin dueño no se usa para generar.

### RN-02 Prioridad obligatoria del proyecto
- Si el proyecto tiene un presupuesto activo asignado, ese es el único presupuesto posible. El presupuesto del usuario nunca se usa mientras el proyecto tenga un presupuesto activo, aunque esté agotado, vencido o no cubra la modalidad.
- Un presupuesto desactivado no cuenta: el proyecto queda como si no tuviera presupuesto.
- Si el proyecto no tiene presupuesto activo asignado, se usa el presupuesto del usuario que genera, si existe.
- Si el proyecto no tiene presupuesto activo y el usuario tampoco, la generación funciona normal sin descuento.

### RN-03 Modalidades
- Solo las generaciones de **video** e **imagen** descuentan presupuesto.
- **Texto** nunca descuenta y nunca se bloquea por presupuesto.
- El presupuesto configura con toggles si aplica a video, a imagen o a ambas.
- Si el presupuesto del proyecto no cubre la modalidad pedida (por ejemplo, presupuesto solo de video y se genera una imagen), la generación funciona normal y sin descuento. No se bloquea y no se usa el presupuesto del usuario.

### RN-04 Saldo calculado
- No existe campo de saldo.
- `saldo = (amount_usd + monto de sobregiro habilitado) + suma de movimientos`, con `amount_usd` firmado: entradas (`allocation`, `transfer_in`, `refund`) positivas y salidas (`debit`, `capture`, `transfer_out`, ajuste negativo) negativas.
- El monto de sobregiro = `amount_usd × overspend_cap_pct / 100` cuando `overspend_enabled = true`. Si está apagado, es 0.
- `overspend_cap_pct` no puede ser menor que 0 ni mayor que 100.
- El historial es la fuente de verdad. Cualquier corrección de admin es un movimiento nuevo.

### RN-05 Sobregiro y mínimo de $3
- El tope de sobregiro se calcula sobre el valor con el que se crea el saldo actual (`amount_usd`).
- Solo se evalúa al generar video o imagen.
- Se permite la generación si, después del débito, el saldo es **mayor o igual a $3**.
- Si un débito dejaría el saldo por debajo de $3, la generación se bloquea.
- Se envía un correo al usuario que creó el presupuesto **solo** cuando el débito sobrepasa `amount_usd + sobregiro`. Ejemplo: monto $100 y sobregiro 10 % dan un tope de $110. Si el débito deja el consumo por encima de $110, se envía el correo. No se envía correo por bajar de $3, por vencimiento ni por alertas de umbral.
- Se pueden cambiar `amount_usd` y `overspend_cap_pct` en cualquier momento. El nuevo tope (`amount_usd + sobregiro`) debe quedar por encima del saldo disponible actual (`tope actual + suma de movimientos con signo`). Si el nuevo tope queda igual o por debajo del saldo disponible, el cambio se rechaza. El cambio se registra con motivo y actor.
- Un cambio que sube el tope por encima del saldo disponible se acepta.

### RN-06 Transferencias y transferible
- `transferable` se puede cambiar en cualquier momento; el cambio se registra con actor y motivo.
- Si `transferable = false`: el presupuesto no puede enviar saldo ni recibir saldo de otro presupuesto. Se rechaza cualquier transferencia.
- Si el presupuesto origen o destino está desactivado, la transferencia se rechaza (ver RN-14).
- Si `transferable = true`: un admin puede transferir saldo total o parcial a otro presupuesto del mismo tenant.
- La transferencia escribe dos filas en la misma transacción: `transfer_out` en el origen y `transfer_in` en el destino, con `related_budget_id`.
- Todos los cambios de saldo quedan registrados en la metadata del historial, tanto entradas (`allocation`, `transfer_in`, `refund`, ajuste positivo) como salidas (`debit`, `capture`, `transfer_out`, ajuste negativo), aunque el presupuesto no sea transferible.

### RN-07 Vencimiento
- `expires_at` es opcional. Sin fecha, no vence.
- Vencido: no se puede usar para generar video ni imagen.
- El creador del presupuesto puede cambiar la fecha a una futura o eliminar el vencimiento. Al hacerlo, el saldo vuelve a estar disponible. El cambio se registra con actor y motivo.
- El vencimiento no genera alertas. No se anula el saldo al vencer; solo queda bloqueado su uso.

### RN-08 Recarga y acumulación
- Se puede recargar un presupuesto con un movimiento `allocation` positivo y el monto se suma al saldo.
- La recarga no modifica `amount_usd`: ese campo sigue siendo la base del sobregiro. El saldo disponible es `amount_usd + sobregiro + movimientos`.
- El cambio queda registrado en el historial con actor y motivo (si no se envía motivo, se usa "recarga").
- Para cambiar la base del sobregiro se edita `amount_usd` (ver RN-05), con la validación de que el nuevo tope quede por encima del saldo disponible.

### RN-09 Descuento exacto
- Antes de llamar al proveedor se reserva el **costo estimado** (movimiento `debit` y cargo `reserved`).
- Al crear la generación se calcula el costo y se llenan `estimated_usd` y `real_usd` con ese valor. Después, el backfill corrige `real_usd` con el costo real.
- La captura usa el costo real si existe; si no, el estimado:
  - `captured_usd = costo real o estimado`.
  - Se agrega un movimiento `capture` con la diferencia entre lo reservado y lo capturado.
- Si la tarea falla o se cancela, se libera la reserva con `refund`.
- Si el costo real llega tarde (backfill), se actualiza `real_usd` en el cargo y en el movimiento, y se agrega un `adjustment` por la diferencia de saldo.
- El débito ya hecho no se bloquea hacia atrás. Si el saldo real queda por debajo de $3, las generaciones siguientes se bloquean hasta recargar.

### RN-10 Trazabilidad e historial
- Todo movimiento registra `actor_user_id`, también cuando el presupuesto es de proyecto.
- `project_id` es opcional en movimientos generales y obligatorio en débitos y capturas de generación.
- El historial muestra columnas de **costo estimado** y **costo real**, además de monto, saldo después, usuario, proyecto y motivo.
- La tabla `generation_budget_charges` relaciona cada generación (`generation_log_id`, `task_id`) con el presupuesto y el monto descontado.
- No se borran presupuestos con movimientos.

### RN-11 Correcciones de admin
- Solo un admin puede corregir. No se edita ni se borra un movimiento.
- La corrección se hace con un movimiento `adjustment` que indica monto con signo, `reason` obligatorio, admin (`actor_user_id`).
- El historial muestra el ajuste con su motivo. El valor anterior queda en el movimiento corregido.
- Si la corrección mueve saldo, el saldo cambia con el ajuste. Si solo anota, no mueve saldo.

### RN-12 Alertas
- Reglas por presupuesto: umbral en porcentaje del saldo respecto del monto original (por ejemplo 80 %, saldo negativo) y canal de aviso opcional.
- Si la regla tiene `channel`, el aviso se envía solo por ese canal de `notify` (por nombre o id); si está vacío, por todos los canales habilitados del tenant (shoutrrr). Un canal inexistente o deshabilitado se registra en el log y no bloquea la operación.
- La alerta se evalúa en generación, backfill, recarga, ajuste y transferencia (en transferencia, sobre ambos presupuestos).
- `budget_alert_state` evita repetir el aviso mientras no cambie el saldo.
- El vencimiento no genera alerta.
- El correo al creador del presupuesto se envía solo cuando un débito de video o imagen deja el consumo por encima de `amount_usd + sobregiro`. Se envía una vez por cada débito que deje el consumo por encima del tope. La captura y el backfill no envían correo (no duplican por la misma tarea).

### RN-13 Concurrencia e idempotencia
- Reserva y captura usan `SELECT ... FOR UPDATE` sobre la fila del presupuesto en una transacción.
- `generation_budget_charges` es único por (`task_id`, `budget_id`). Una repetición de la misma tarea no descuenta dos veces.

### RN-14 Desactivación
- Un presupuesto se puede desactivar y reactivar.
- Al eliminar (soft delete) un proyecto, sus presupuestos activos se desactivan automáticamente con un movimiento de ajuste auditado (actor y motivo "proyecto eliminado"). El historial queda intacto.
- Desactivado: no se usa para generar, no recibe débitos, no envía ni recibe transferencias y no se muestra como disponible.
- Desactivado: para su proyecto (o usuario) cuenta como si no tuviera presupuesto. Si el proyecto tiene un presupuesto desactivado, se usa el presupuesto del usuario si existe.
- El historial queda intacto y visible.

### RN-16 Creación de proyecto y selector de presupuesto
- Al crear un proyecto, el selector de presupuesto lista solo presupuestos con `active = true` y sin dueño asignado.
- Un presupuesto con dueño asignado (a un proyecto o a un usuario) no aparece en el selector de creación de proyectos.
- Los presupuestos desactivados tampoco aparecen.
- El selector permite elegir un presupuesto existente o crear uno nuevo con una modal que abre el formulario de creación.
- Si se crea un presupuesto nuevo desde la modal, nace asignado a ese proyecto al guardar el proyecto. Si se elige uno existente, queda asignado a ese proyecto al guardar el proyecto.
- La asignación y la creación del proyecto van en la misma transacción: no se crea un presupuesto huérfano si falla el proyecto.

### RN-15 Permisos
- Toda la gestión (crear, editar, recargar, transferir, clonar, desactivar, corregir, reglas de alerta) es de admin, en `admin/...`. `POST /budgets` exige admin; un usuario común solo crea presupuesto dentro del alta de proyecto (`new_budget` en `/events`).
- El creador del presupuesto puede cambiar o quitar el vencimiento.
- Un usuario común puede ver el presupuesto aplicado a su generación.

## 7. Requisitos funcionales

| ID | Requisito | Regla |
|---|---|---|
| FR-01 | Crear presupuesto de proyecto o de usuario con monto en USD. | RN-01 |
| FR-02 | Configurar al crear: monto, transferible, sobregiro y tope, vencimiento, aplica a video/imagen. | RN-05, RN-06, RN-07 |
| FR-03 | Rechazar cambio de tipo de asignación. | RN-01 |
| FR-04 | Editar monto, porcentaje de sobregiro, transferible y toggles de video e imagen con registro de actor y motivo. Rechazar el cambio de monto o sobregiro si el nuevo tope no queda por encima del saldo disponible. | RN-01, RN-03, RN-05, RN-06, RN-08 |
| FR-05 | Aplicar presupuesto de proyecto con prioridad y no usar el del usuario mientras exista presupuesto en el proyecto. | RN-02 |
| FR-06 | No descontar ni bloquear texto, ni modalidades no cubiertas. | RN-03 |
| FR-07 | Calcular saldo desde el historial; permitir generación si queda saldo ≥ $3. | RN-04, RN-05 |
| FR-08 | Enviar correo al creador al sobrepasar monto + sobregiro. | RN-05, RN-12 |
| FR-09 | Reservar, capturar real o estimado, devolver en fallo. | RN-09 |
| FR-10 | Corregir costo real en backfill con ajuste de saldo. | RN-09 |
| FR-11 | Transferir solo si es transferible; registrar entradas y salidas. | RN-06 |
| FR-12 | Bloquear vencidos para video e imagen; permitir al creador cambiar o quitar la fecha. | RN-07 |
| FR-13 | Mostrar historial con usuario siempre, proyecto opcional, costo estimado y costo real. | RN-10 |
| FR-14 | Permitir corrección de admin solo por ajuste auditado. | RN-11 |
| FR-15 | Alertas por umbral sin duplicados; vencimiento sin alertas. | RN-12 |
| FR-16 | Desactivar y reactivar presupuestos. Un presupuesto desactivado deja de contar como presupuesto del proyecto. | RN-14 |
| FR-17 | Clonar presupuesto: abrir formulario de creación con los datos del presupuesto elegido. | RN-15 |
| FR-18 | Gestionar todo desde `admin/...`. | RN-15 |
| FR-19 | En creación de proyecto, listar solo presupuestos activos y sin asignación. | RN-16 |

## 8. Endpoints propuestos

Base: `/api/v1`. Todos con el middleware de auth y tenant. Gestión solo admin.

- `POST /budgets` — crear presupuesto.
- `GET /budgets` — listar con filtros por tipo, dueño, estado, proyecto.
- `GET /budgets/:id` — detalle con saldo calculado, configuración y estado.
- `GET /budgets/mine` — presupuestos creados por el usuario actual (el creador no admin ve y edita el vencimiento desde el detalle del proyecto).
- `POST /budgets/:id/clone` — abre el formulario con los datos (o devuelve el borrador para el formulario). No crea hasta que el admin confirme.
- `PATCH /budgets/:id` — monto, sobregiro, transferible, vencimiento, toggles de modalidad, activo/inactivo.
- `POST /budgets/:id/allocations` — recargar.
- `POST /budgets/:id/transfers` — transferir a otro presupuesto.
- `GET /budgets/:id/movements` — historial paginado con usuario, proyecto, estimado y real.
- `POST /budgets/:id/adjustments` — corrección de admin con motivo.
- `GET /budgets/:id/charges` — generaciones y descuentos del presupuesto.
- `GET /budget-charges/:taskId` — presupuesto aplicado a una generación. Un usuario común solo puede leer tareas propias; un admin, cualquiera.
- `GET /budget-charges?task_ids=a,b` — cargos de varias tareas (para mostrar el presupuesto en el listado del proyecto). Mismo control de acceso.
- `GET/POST/PATCH/DELETE /budgets/:id/alert-rules` — reglas de alerta.
- `GET /projects/:id/budgets` — presupuestos del proyecto.
- `GET /budgets/available` — presupuestos activos y sin asignación para el selector de creación de proyecto.
- Alta del proyecto (`POST /projects`): acepta `budget_id` (presupuesto sin dueño existente) o los datos del presupuesto nuevo; en ambos casos lo asigna al proyecto en la misma transacción.

## 9. Puntos de enganche en el backend

- `agency.Core.GenerateUnified`: resolver presupuesto y reservar antes de llamar al proveedor. Solo video e imagen.
- `updateLogWithFinalStatus`: capturar al terminar con éxito; `refund` en fallo o cancelación.
- Backfill de costo (`ApplyCostBackfill`, `ApplyProviderCostByID`): corregir `real_usd` y agregar el ajuste de saldo.
- `notify`: envío de alertas por los canales del tenant. El correo al creador del presupuesto se envía por un SMTP global del backend (variables `SMTP_HOST`, `SMTP_PORT`, `SMTP_USER`, `SMTP_PASSWORD`, `SMTP_FROM`, `SMTP_TLS`). Si el SMTP está vacío, no se envía el correo y se registra en el log.
- `RequireRole(2)`: protección de endpoints de gestión.
- Todas las superficies (REST, agente, MCP) pasan por `GenerateUnified`, así que la regla aplica en todas.
- Módulo nuevo `internal/modules/budget`, registrado en `internal/modules/registry.go`. Migración `00017_project_budgets.sql`, ajustes en `00018_budget_hardening.sql` y restricción 0–100 de `overspend_cap_pct` en `00019_budget_overspend_range.sql`.

## 10. Pantallas (frontend)

- **/admin/presupuestos**: tabla de presupuestos con saldo calculado, monto, tipo, dueño, estado, vencimiento y acciones: editar, recargar, transferir, clonar, desactivar y ver historial. Se registra en `admin.routes.ts` bajo la consola de admin (como `/admin/models`).
- **Formulario de creación/edición**: tipo, dueño (proyecto o usuario), monto, transferible, sobregiro (toggle + porcentaje), vencimiento opcional, toggles de video e imagen. Al editar, rechaza el nuevo monto + sobregiro si no queda por encima del saldo disponible.
- **Creación de proyecto**: selector de presupuesto con solo presupuestos activos y sin asignación. Botón para crear uno nuevo: abre el formulario de presupuesto en una modal. Al guardar el proyecto, el presupuesto queda asignado a ese proyecto.
- **Clonar**: desde la tabla, abre el mismo formulario en modo nuevo con los datos del presupuesto elegido, pero sin dueño asignado (para no duplicar el presupuesto activo del original). El admin puede cambiar lo que quiera antes de guardar. El clon nace sin historial y sin relación con el original.
- **Detalle de presupuesto**: historial con columnas de usuario, proyecto, costo estimado, costo real, monto, saldo resultante y motivo; pestaña de generaciones descontadas; reglas de alerta; corrección de admin.
- **Generación**: cada tarjeta de generación del proyecto muestra el presupuesto aplicado y el descuento (`charged_usd` o el estimado si sigue reservada).
- **Bloqueo**: mensaje claro cuando falta presupuesto, está vencido o desactivado, o al débito le faltan los $3 mínimos.

## 11. Criterios de aceptación

1. **Tipo inmutable.** Dado un presupuesto creado como `project`, cuando se intenta cambiarlo a `user`, el sistema devuelve error.
2. **Prioridad.** Dado un proyecto con presupuesto y un usuario con presupuesto, el descuento va al del proyecto y el del usuario no cambia.
3. **Sin respaldo.** Dado un proyecto con presupuesto agotado o vencido y un usuario con saldo, la generación de video o imagen se bloquea y el saldo del usuario no cambia.
4. **Usuario solo sin presupuesto de proyecto.** Sin presupuesto en el proyecto, la generación de video descuenta del presupuesto del usuario.
5. **Modalidad no cubierta.** Presupuesto del proyecto solo de video + generación de imagen: la imagen funciona normal, sin descuento y sin error.
6. **Texto.** Una generación de texto nunca descuenta y nunca se bloquea por presupuesto.
7. **Saldo calculado.** Con monto $100, sobregiro 20 % y movimientos por $30, el saldo mostrado es $90. No existe campo de saldo en la base.
8. **Mínimo $3.** Con saldo $3.50 y una generación de $1, se bloquea. Con saldo $10 y una generación de $1, se permite.
9. **Correo por sobrepaso.** Con monto $100 y sobregiro 10 % (tope $110), un débito que deja el consumo en $111 envía correo al creador del presupuesto. Un débito que deja el consumo en $109 no envía correo. Bajar de $3 o vencer no envía correo.
9b. **Editar monto y sobregiro.** Con saldo disponible $50, se rechaza un cambio que deje el tope en $50 o menos, y se acepta uno que deje el tope en $51 o más.
10. **Vencimiento.** Vencido, las generaciones de video e imagen se bloquean. El creador cambia la fecha a una futura y vuelve a funcionar. Sin fecha, no vence. No se envía alerta por vencimiento.
11. **Transferible.** Con `transferable = false` no puede enviar ni recibir. Con `transferable = true` envía y recibe, y el historial muestra `transfer_out` y `transfer_in`. El campo se puede cambiar y el cambio queda registrado.
12. **Historial.** Todo movimiento tiene `actor_user_id`. Los débitos de generación tienen `project_id`. Se ven las columnas de costo estimado y costo real.
13. **Costo.** Al generar se calculan y llenan estimado y real. En el backfill se corrige el real y se agrega el ajuste de saldo.
14. **Corrección.** Un admin agrega un `adjustment` con motivo; el historial muestra el ajuste y nunca borra filas.
15. **Desactivar.** Un presupuesto desactivado no se usa para generar; al reactivarlo vuelve a estar disponible. Si el proyecto tiene un presupuesto desactivado y el usuario tiene presupuesto, la generación usa el del usuario.
15b. **Selector de proyecto.** Al crear un proyecto, el selector lista solo presupuestos activos y sin asignación. Un presupuesto asignado a otro dueño o desactivado no aparece.
15c. **Crear presupuesto desde el proyecto.** Desde el selector del proyecto se abre una modal con el formulario de presupuesto. Al guardar el proyecto, el presupuesto queda asignado a ese proyecto y ya no aparece en el selector de otros proyectos.
15d. **Presupuesto sin dueño.** Un presupuesto creado sin dueño no se usa para generar hasta que se asigne. Al asignarlo, el dueño queda fijo.
16. **Clonar.** Desde la tabla, "Clonar" abre el formulario en modo nuevo con los datos del presupuesto. Al guardar se crea un presupuesto nuevo, sin historial.
16b. **Toggles editables.** Un presupuesto creado solo para video se puede editar a imagen o a ambas. El cambio queda registrado con actor y motivo. Si se apaga una modalidad, las generaciones siguientes de esa modalidad no descuentan y no se bloquean. Debe quedar al menos una modalidad activa.
17. **Gestión en admin.** Todas las pantallas de presupuesto están bajo `admin/...`.
18. **Idempotencia.** Repetir la misma tarea no genera un segundo débito.

## 12. Fuera de alcance (primera versión)

- Facturación o cobro real al cliente final.
- Presupuestos multi-moneda.
- Aprobaciones por flujo de trabajo.
- Presupuesto por pieza o por programa (solo proyecto y usuario).
- Devolución automática del saldo vencido.

## 13. Preguntas abiertas para el equipo

Sin preguntas abiertas.

Pendiente para después: evaluar si conviene configurar SMTP por tenant. La primera versión usa el SMTP global del compose del backend.
