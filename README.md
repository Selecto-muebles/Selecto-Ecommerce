# Selecto Ecommerce

API principal de Selecto para identidad, catalogo, stock, ordenes, checkout, clientes y administracion.

## Desarrollo local

```bash
cp .env.example .env
go run ./cmd/api
```

Validacion:

```bash
go test ./...
go test -race ./...
go vet ./...
```

## Configuracion

Todas las credenciales se reciben por variables de entorno y `.env.example` contiene solamente placeholders. En GCP se vinculan desde Secret Manager; ningún valor secreto se copia al repositorio.

## Comunicaciones y pagos

- `POST /marketing/newsletter` y `POST /marketing/newsletter/unsubscribe` administran consentimiento comercial.
- `GET /admin/marketing/subscriptions` y `GET /admin/communications/outbox` permiten operar suscripciones y correo transaccional.
- El contrato interno de pagos admite la identidad numérica heredada y la identidad externa `payment_provider/provider_payment_id`.

## Configuración de tienda y envío

- `GET /store-settings` (pública, cacheable 60 s) devuelve canales de atención, plazo de entrega y reglas de envío; `PUT /admin/store-settings` las reemplaza con registro en auditoría.
- `GET /shipping/quote?postal_code=1425` aplica la misma regla que la creación de orden: sin rangos configurados el envío es gratis en todo el país; con rangos, fuera de ellos se cobra `out_of_zone_shipping_fee`.
- `orders.total` es siempre el monto cobrado (productos + `shipping_fee`); es lo que recibe Pagos y lo que compara el webhook.

## Migración controlada

La transición desde Destry reutiliza los recursos aprobados en lugar de duplicarlos. La base conserva esquemas, identificadores, usuarios, roles y versiones de sesión; la continuidad de tokens requiere mantener el secreto JWT durante el corte. Las referencias de infraestructura y sus permisos se verifican por separado antes de promover una imagen.
