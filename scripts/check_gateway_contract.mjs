import { readFileSync } from "node:fs";

const spec = JSON.parse(
  readFileSync(new URL("../ops/api-gateway/openapi.json", import.meta.url), "utf8"),
);

const expectedPathCount = 122;
const requiredMethods = new Map([
  ["/auth/session/refresh", "post"],
  ["/auth/session/logout", "post"],
  ["/payments/mercadopago/callback", "get"],
  ["/payments/mercadopago/resultado", "get"],
  ["/admin/marketplace/status", "get"],
  ["/admin/marketplace/start", "post"],
  ["/admin/marketplace/activate", "post"],
  ["/checkout/card-payment", "post"],
  ["/health", "get"],
  ["/legal/terms", "get"],
  ["/consumer/withdrawals", "post"],
  ["/admin/legal/terms", "get"],
  ["/admin/legal/terms/editor", "get"],
  ["/admin/legal/terms/draft/{index}", "patch"],
  ["/admin/legal/terms/publish", "post"],
  ["/admin/consumer-requests", "get"],
  ["/admin/consumer-requests/{id}", "patch"],
  ["/seo/head", "get"],
  ["/seo/product-exists/{id}", "get"],
  ["/sitemap.xml", "get"],
  ["/admin/categories/{id}", "patch"],
  ["/admin/categories/{id}", "delete"],
  ["/admin/categories/reorder", "patch"],
  ["/marketing/newsletter/unsubscribe/confirm", "post"],
  ["/communications/brevo/webhook", "post"],
  ["/admin/communications/brevo/events", "get"],
  ["/admin/communications/brevo/status", "get"],
  ["/admin/marketing/subscriptions/{id}/sync", "post"],
  ["/marketing/newsletter", "post"],
  ["/marketing/newsletter/unsubscribe", "post"],
  ["/admin/marketing/subscriptions", "get"],
  ["/admin/communications/outbox", "get"],
  ["/admin/payments/records/{record_id}", "get"],
  ["/products/{id}/reviews", "post"],
  ["/admin/product-reviews", "get"],
  ["/admin/product-reviews/{id}", "patch"],
  ["/admin/auth/password/forgot", "post"],
  ["/admin/auth/password/reset", "post"],
  ["/admin/products/{id}", "delete"],
  ["/admin/product-families", "get"],
  ["/admin/product-families", "post"],
  ["/admin/integrations/gestionar/status", "get"],
  ["/admin/integrations/gestionar/pickup-times", "get"],
  ["/admin/integrations/gestionar/dispatches", "get"],
  ["/admin/integrations/gestionar/dispatches/export", "get"],
  ["/admin/integrations/gestionar/dispatches/{id}/preview", "get"],
  ["/admin/logistics/batches", "get"],
  ["/admin/logistics/batches/prepare", "post"],
  ["/admin/logistics/batches/{id}/export", "get"],
  ["/admin/logistics/batches/{id}/handoff", "post"],
  ["/admin/payment-reviews", "get"],
  ["/admin/payment-reviews/{id}/resolve", "post"],
  ["/store-settings", "get"],
  ["/shipping/quote", "get"],
  ["/admin/store-settings", "get"],
  ["/admin/store-settings", "put"],
  ["/admin/auth/logout", "post"],
  ["/media/{key}", "get"],
  ["/integrations/{provider}/callback", "get"],
  ["/admin/media", "get"],
  ["/admin/media", "post"],
  ["/admin/media/{id}", "get"],
  ["/admin/media/{id}", "patch"],
  ["/admin/media/{id}", "delete"],
  ["/admin/media/{id}/complete", "post"],
  ["/admin/media/{id}/replace", "post"],
  ["/admin/integrations", "get"],
  ["/admin/integrations/{provider}/start", "post"],
  ["/admin/integrations/{provider}/sync", "post"],
  ["/admin/integrations/{provider}/disconnect", "post"],
  ["/admin/reports/channels", "get"],
  ["/admin/reports/marketing", "get"],
  ["/admin/mercadolibre/listings", "get"],
  ["/admin/mercadolibre/listings/{item_id}", "put"],
  ["/admin/products/{id}/cost", "put"],
  ["/admin/meta/options", "get"],
  ["/admin/meta/settings", "put"],
  ["/admin/meta/campaigns", "get"],
  ["/admin/meta/campaigns/{id}", "patch"],
  ["/admin/meta/ads", "post"],
]);

const errors = [];
const paths = spec.paths ?? {};
if (Object.keys(paths).length !== expectedPathCount) {
  errors.push(
    `expected ${expectedPathCount} paths, found ${Object.keys(paths).length}; review intentional additions or removals`,
  );
}

for (const [path, method] of requiredMethods) {
  if (!paths[path]?.[method]) errors.push(`missing ${method.toUpperCase()} ${path}`);
}
for (const [path, methods] of Object.entries(paths)) {
  if (!methods.options) errors.push(`missing OPTIONS ${path}`);
}

if (errors.length > 0) {
  console.error(`Gateway contract validation failed:\n- ${errors.join("\n- ")}`);
  process.exit(1);
}

console.log(`Gateway contract validated: ${expectedPathCount} paths with OPTIONS.`);
