# API Gateway de Ecommerce durante el corte a Selecto

`openapi.json` contiene las 122 rutas vigentes de Ecommerce, incluidas categorías,
contenido editorial, reseñas, recuperación de acceso administrativo, términos
públicos, arrepentimiento, edición versionada de artículos legales y cuatro
consultas administrativas de solo lectura para preparar la operación con Gestionar. Mantiene
los contratos existentes, incluidos `GET`/`OPTIONS
/admin/payments/records/{record_id}` y `DELETE /admin/products/{id}`. Incluye
también las cuatro rutas de tandas persistentes (`/admin/logistics/batches`,
`/prepare`, `/{id}/export`, `/{id}/handoff`), la descarga de despachos y la
renovación de sesiones de clientes. Agrega además `GET`/`POST
/admin/product-families` para crear publicaciones con variantes desde Admin.
Desde diciembre de 2026 suma la configuración de tienda editable desde Admin:
`GET /store-settings` (pública, `Cache-Control: public, max-age=60`), `GET
/shipping/quote?postal_code=1425` (pública) y `GET`/`PUT /admin/store-settings`
(admin, con auditoría), `POST /admin/auth/logout` (revoca en el servidor
todas las sesiones del admin) y `GET /seo/product-exists/{id}`, que el nginx del
storefront consulta con `auth_request` para responder 404 real en
`/productos/<id>`: devuelve 204 si el producto existe y está publicado y 403 si
no (sin cuerpo ni datos del producto). Las rutas de revisión manual de pagos
(`/admin/payment-reviews` y `/admin/payment-reviews/{id}/resolve`) ya estaban en
este archivo pero no en la configuración activa del Gateway: hay que publicarla.
Con la v2 suma la biblioteca (`/media/{key}` pública y `/admin/media*`), las
integraciones (`/admin/integrations*` y el retorno público
`/integrations/{provider}/callback`), los reportes y las acciones de Meta.
El backend continúa siendo el Cloud Run privado
`destry-ecommerce-staging`; no se crea otro Gateway, servicio, red ni
balanceador.

La activación queda deliberadamente fuera de GitHub Actions. Requiere un operador
autenticado, comparación de rutas y una ventana de smoke controlada. Desplegar
solo Ecommerce no activa rutas nuevas: API Gateway las rechaza con 404 antes de
que la petición llegue a Cloud Run.

## Recursos fijos

- Proyecto: `destry-development`.
- API: `destry-ecommerce-staging-api`.
- Gateway: `destry-ecommerce-staging-gw` en `us-east1`.
- Cuenta de backend: `destry-gateway@destry-development.iam.gserviceaccount.com`.
- Configuración de rollback: la API Config activa capturada antes de cada corte.

## Activación segura

Desde este directorio, reemplazar `<config-id>` por un nombre inmutable que
incluya el SHA certificado:

```bash
gcloud api-gateway api-configs create <config-id> \
  --api=destry-ecommerce-staging-api \
  --openapi-spec=openapi.json \
  --backend-auth-service-account=destry-gateway@destry-development.iam.gserviceaccount.com \
  --project=destry-development

gcloud api-gateway gateways update destry-ecommerce-staging-gw \
  --api=destry-ecommerce-staging-api \
  --api-config=<config-id> \
  --location=us-east1 \
  --project=destry-development
```

Antes de actualizar se debe capturar el ID activo para rollback y comprobar que
la configuración compilada conserva las 122 rutas esperadas. Después se prueban
`/health`, catálogo, autenticación, CORS, recuperación administrativa,
eliminación protegida de productos, newsletter, comunicaciones y detalle
multiproveedor del Backoffice. También se comprueba que
`GET https://api.selectosport.com/legal/terms` responde 200 con versión y
`body_markdown`, y que el panel admin puede cargar el documento y la bandeja.
Para Gestionar, verificar que las cuatro rutas administrativas de lectura
(`status`, `pickup-times`, `dispatches` y `dispatches/{id}/preview`) devuelven
401 sin sesión (no 404), y que sus preflights `OPTIONS` desde
`admin.selectosport.com` responden correctamente. Se puede repetir la comprobación con:

```bash
SELECTO_API_URL=https://api.selectosport.com node ../../scripts/smoke_gestionar_gateway.mjs
```

La prueba también verifica las cuatro rutas de tandas. Para las dos rutas de
escritura solo ejecuta `OPTIONS`; nunca crea tandas ni registra entregas. Antes
de publicar esta configuración, la API Config antigua devuelve 404 para esas
rutas aunque el backend actualizado ya esté desplegado.

La bandeja y la vista previa muestran datos internos de órdenes pagadas. No envían
pedidos a Gestionar ni certifican su API externa; el proveedor permanece
desactivado hasta confirmar contrato de ventas normales, URL HTTPS y credenciales.

## Rollback

```bash
gcloud api-gateway gateways update destry-ecommerce-staging-gw \
  --api=destry-ecommerce-staging-api \
  --api-config=<config-id-anterior> \
  --location=us-east1 \
  --project=destry-development
```

Las configuraciones anteriores no se eliminan.
