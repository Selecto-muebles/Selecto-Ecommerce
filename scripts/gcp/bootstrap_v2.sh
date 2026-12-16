#!/usr/bin/env bash
# Prepara en GCP lo que necesitan la biblioteca de medios y las integraciones.
# Lo corre un operador una sola vez, después de desplegar la versión que trae el
# job integrations-sync. Se puede repetir: no borra ni reemplaza nada existente.
# Nunca imprime secretos.
set -euo pipefail

PROJECT=destry-development
REGION=southamerica-east1
BUCKET="${MEDIA_BUCKET:-selecto-medios-destry}"
API=destry-ecommerce-staging
EMAIL_JOB=destry-email-outbox-staging
SOURCE_JOB=destry-expire-orders-staging
SYNC_JOB=destry-integrations-sync-staging
RUNTIME="destry-ecommerce-runtime@${PROJECT}.iam.gserviceaccount.com"
GITHUB="github-ecommerce@${PROJECT}.iam.gserviceaccount.com"
SCHEDULER="destry-scheduler@${PROJECT}.iam.gserviceaccount.com"
KEY_SECRET=destry-integrations-encryption-key
COMMON=(--project="${PROJECT}" --region="${REGION}" --quiet)

# 1. Bucket privado. El público accede solo a través de la API y su CDN.
if ! gcloud storage buckets describe "gs://${BUCKET}" --project="${PROJECT}" >/dev/null 2>&1; then
  gcloud storage buckets create "gs://${BUCKET}" --project="${PROJECT}" --location="${REGION}" \
    --default-storage-class=STANDARD --uniform-bucket-level-access --public-access-prevention --soft-delete-duration=7d
fi
gcloud storage buckets add-iam-policy-binding "gs://${BUCKET}" --member="serviceAccount:${RUNTIME}" \
  --role=roles/storage.objectUser --project="${PROJECT}" >/dev/null

# 2. Clave que cifra los permisos de Mercado Libre y Meta. Si se pierde, solo hay
# que volver a conectar las cuentas.
if ! gcloud secrets describe "${KEY_SECRET}" --project="${PROJECT}" >/dev/null 2>&1; then
  head -c 32 /dev/urandom | base64 | tr -d '\n' |
    gcloud secrets create "${KEY_SECRET}" --project="${PROJECT}" --replication-policy=automatic --data-file=-
fi
gcloud secrets add-iam-policy-binding "${KEY_SECRET}" --member="serviceAccount:${RUNTIME}" \
  --role=roles/secretmanager.secretAccessor --project="${PROJECT}" >/dev/null

# 3. Aplicaciones de Mercado Libre y Meta: se activan cuando existen sus datos.
VARS="MEDIA_BUCKET=${BUCKET}"
SECRETS="INTEGRATIONS_ENCRYPTION_KEY=${KEY_SECRET}:latest"
enable_app() {
  local prefix="$1" id="$2" secret="$3" provider="$4" id_name="$5" secret_name="$6"
  if [ -z "${id}" ] || ! gcloud secrets describe "${secret}" --project="${PROJECT}" >/dev/null 2>&1; then
    echo "${provider}: sin configurar (falta el ID o el secreto ${secret})"
    return
  fi
  gcloud secrets add-iam-policy-binding "${secret}" --member="serviceAccount:${RUNTIME}" \
    --role=roles/secretmanager.secretAccessor --project="${PROJECT}" >/dev/null
  VARS+=",${id_name}=${id},${prefix}_REDIRECT_URL=https://api.selectosport.com/integrations/${provider}/callback"
  SECRETS+=",${secret_name}=${secret}:latest"
  echo "${provider}: configurado"
}
enable_app MERCADOLIBRE "${MERCADOLIBRE_CLIENT_ID:-}" destry-mercadolibre-client-secret mercadolibre MERCADOLIBRE_CLIENT_ID MERCADOLIBRE_CLIENT_SECRET
enable_app META "${META_APP_ID:-}" destry-meta-app-secret meta META_APP_ID META_APP_SECRET

# 4. Job que actualiza los datos cada 15 minutos.
IMAGE="$(gcloud run jobs describe "${SOURCE_JOB}" "${COMMON[@]}" --format='value(spec.template.spec.template.spec.containers[0].image)')"
if ! gcloud run jobs describe "${SYNC_JOB}" "${COMMON[@]}" >/dev/null 2>&1; then
  gcloud run jobs create "${SYNC_JOB}" "${COMMON[@]}" --image="${IMAGE}" --args=job,integrations-sync \
    --service-account="${RUNTIME}" --network=destry-vpc --subnet=destry-serverless-sa-east1 --vpc-egress=private-ranges-only \
    --cpu=1 --memory=512Mi --max-retries=0 --task-timeout=540 \
    --set-env-vars="APP_ENV=production,DB_SCHEMA=commerce,DB_MAX_CONNS=4,DB_MIN_CONNS=0,JOB_TIMEOUT=8m,STOREFRONT_URL=https://selectosport.com,${VARS}" \
    --set-secrets="DATABASE_URL=destry-ecommerce-database-url:latest,PUBLIC_ID_SECRET=$(gcloud run services describe "${API}" "${COMMON[@]}" --format=json | jq -r '.spec.template.spec.containers[0].env[] | select(.name=="PUBLIC_ID_SECRET") | .valueFrom.secretKeyRef | "\(.name):\(.key)"'),${SECRETS}"
else
  gcloud run jobs update "${SYNC_JOB}" "${COMMON[@]}" --update-env-vars="${VARS}" --update-secrets="${SECRETS}"
fi
gcloud run jobs add-iam-policy-binding "${SYNC_JOB}" "${COMMON[@]}" --member="serviceAccount:${GITHUB}" --role=roles/run.developer >/dev/null
gcloud run jobs add-iam-policy-binding "${SYNC_JOB}" "${COMMON[@]}" --member="serviceAccount:${SCHEDULER}" --role=roles/run.invoker >/dev/null
if ! gcloud scheduler jobs describe "${SYNC_JOB}" --project="${PROJECT}" --location="${REGION}" >/dev/null 2>&1; then
  gcloud scheduler jobs create http "${SYNC_JOB}" --project="${PROJECT}" --location="${REGION}" --schedule='*/15 * * * *' --time-zone=Etc/UTC \
    --uri="https://run.googleapis.com/v2/projects/${PROJECT}/locations/${REGION}/jobs/${SYNC_JOB}:run" --http-method=POST \
    --oauth-service-account-email="${SCHEDULER}" --oauth-token-scope=https://www.googleapis.com/auth/cloud-platform \
    --attempt-deadline=300s --max-retry-attempts=1
fi

# 5. La API y el job que muda los archivos usan la misma configuración.
gcloud run services update "${API}" "${COMMON[@]}" --update-env-vars="${VARS}" --update-secrets="${SECRETS}"
gcloud run jobs update "${EMAIL_JOB}" "${COMMON[@]}" --update-env-vars="MEDIA_BUCKET=${BUCKET}"
echo "Listo. Falta publicar el Gateway (ops/api-gateway/README.md) y mudar los archivos (docs/V2_MEDIOS_E_INTEGRACIONES.md)."
