# Biblioteca de medios, origen de ventas, Mercado Libre y Meta

Todo nace apagado. Sin `MEDIA_BUCKET` los archivos siguen en PostgreSQL; sin los
datos de cada aplicación, sus botones no se habilitan. El origen de cada venta se
guarda desde el primer deploy.

## Puesta en marcha

1. Desplegar Ecommerce (aplica las migraciones 035 y 036, aditivas).
2. `bash scripts/gcp/bootstrap_v2.sh` (bucket, clave de cifrado, job y horario).
3. Publicar el Gateway con las 122 rutas (`ops/api-gateway/README.md`).
4. Desplegar Admin y Storefront.
5. Mudar los archivos, en dos pasos separados:
   - `gcloud run jobs execute destry-email-outbox-staging --args=job,media-migrate --wait`
     copia al bucket y no borra nada. Se puede repetir.
   - Comprobar la tienda. Mientras la base conserve la copia, una falla del
     bucket no deja a la tienda sin fotos.
   - `... --args=job,media-purge --wait` libera la base: borra cada copia solo
     después de leer la del bucket y comprobar que es idéntica.

Volver atrás: hasta el paso `media-purge`, alcanza con la revisión anterior de la
API, salvo para archivos elegidos desde la biblioteca después del cambio. Después
del purge, la versión anterior ya no tiene de dónde leer las fotos.

## Aplicación de Mercado Libre

Se crea una vez en developers.mercadolibre.com.ar con cualquier cuenta que tenga
su identidad validada; no hace falta que sea la que vende.

- Redirect URI: `https://api.selectosport.com/integrations/mercadolibre/callback`
- Permisos: «Ventas y envíos» en solo lectura, con acceso sin conexión
  (`offline_access`). Sin PKCE obligatorio. Separada de la de Mercado Pago.
- Guardar el secreto: `gcloud secrets create destry-mercadolibre-client-secret --data-file=-`
- Activar: `MERCADOLIBRE_CLIENT_ID=<id> bash scripts/gcp/bootstrap_v2.sh`

El botón lo toca el titular de la cuenta vendedora (un colaborador no puede).

## Aplicación de Meta

Se crea en developers.facebook.com, de tipo Empresa, con Marketing API y Login.

- Redirect URI: `https://api.selectosport.com/integrations/meta/callback`
- Con acceso estándar, quien conecta tiene que tener un rol en la aplicación y
  administrar la cuenta publicitaria, el píxel y la página.
- Guardar el secreto: `gcloud secrets create destry-meta-app-secret --data-file=-`
- Activar: `META_APP_ID=<id> bash scripts/gcp/bootstrap_v2.sh`

## Reglas que no hay que romper

- La llave de renovación de Mercado Libre sirve una vez: se renueva con la fila
  bloqueada y la respuesta se guarda en la misma transacción.
- `sale_fee` se toma por unidad. **Confirmar con una venta real de más de una
  unidad** antes de confiar en las comisiones.
- El costo de envío se cuenta una vez por envío, no por orden.
- Meta informa la misma compra con varios nombres: se usa el primero, nunca la suma.
- Un dato que no se informó es NULL y se muestra «Sin dato», nunca 0.
- El aviso de compra usa `purchase-<id público>`, igual que el píxel de la tienda.
- IP, navegador e identificadores de Meta se guardan solo si el comprador aceptó
  las cookies de publicidad (`ads_consent`). Sin eso, la compra no se avisa a Meta.
- La IP y el navegador del comprador se borran al avisar la compra o a los 8 días.
- Subir presupuestos, activar o crear anuncios respeta el tope de Integraciones;
  todo se crea en pausa y queda en auditoría antes de enviarse.
