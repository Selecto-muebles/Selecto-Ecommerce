package email

import (
	"encoding/json"
	"fmt"
	"html"
	"strings"
)

// Public storefront asset. The wordmark remains readable when an email client
// does not load remote images.
const emailLogoURL = "https://selectosport.com/logo-selecto.png"

func present(payload map[string]any, key string) bool {
	value, ok := payload[key]
	return ok && value != nil && fmt.Sprint(value) != ""
}

func Render(template string, raw json.RawMessage) (string, string, error) {
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", "", err
	}
	value := func(key string) string { return html.EscapeString(fmt.Sprint(payload[key])) }
	button := func(label, url string) string {
		return `<p><a style="display:inline-block;background:#111;color:#fff;padding:12px 18px;text-decoration:none" href="` + url + `">` + label + `</a></p>`
	}
	wrapper := func(content string) string {
		return `<!doctype html><html><body style="font-family:Arial,sans-serif;color:#171717;line-height:1.5"><main style="max-width:640px;margin:auto;padding:24px">` +
			`<table role="presentation" cellpadding="0" cellspacing="0" style="border-collapse:collapse;margin:0 0 28px"><tr>` +
			`<td style="width:42px;vertical-align:middle"><img src="` + emailLogoURL + `" width="32" height="43" alt="" style="display:block;border:0;width:32px;height:43px"></td>` +
			`<td style="vertical-align:middle"><h1 style="margin:0;font-size:24px;line-height:1.2;letter-spacing:-1px;color:#171717">SELECTO</h1></td>` +
			`</tr></table>` + content + `<hr><p style="font-size:12px;color:#666">Este mensaje fue generado automáticamente. No compartas enlaces de seguridad.</p></main></body></html>`
	}
	switch template {
	case "verify_email":
		return "Verificá tu cuenta Selecto", wrapper(`<h2>Confirmá tu email</h2><p>Usá este enlace para activar tu cuenta.</p>` + button("Verificar email", value("url"))), nil
	case "password_reset":
		return "Restablecé tu contraseña Selecto", wrapper(`<h2>Restablecer contraseña</h2><p>El enlace vence en 30 minutos. Si no lo pediste, ignorá este mensaje.</p>` + button("Crear nueva contraseña", value("url"))), nil
	case "order_created":
		content := `<h2>Orden ` + value("order_id") + ` creada</h2><p>Reservamos tus productos mientras completás el pago.</p>`
		amounts := `<strong>Total de productos: ` + value("total") + `</strong>`
		if present(payload, "shipping_fee") {
			amounts = `Productos: ` + value("subtotal") + `<br>Envío a domicilio: ` + value("shipping_fee") + `<br><strong>Total: ` + value("total") + `</strong>`
		}
		content += `<section style="border:1px solid #bbb;padding:16px;margin:20px 0"><p style="margin:0 0 8px;font-size:12px;text-transform:uppercase">Constancia de orden</p><p style="margin:0">` + amounts + `</p><p style="margin:8px 0 0;font-size:12px;color:#666">Documento informativo. No válido como factura fiscal.</p></section>`
		return "Recibimos tu orden " + value("order_id"), wrapper(content + button("Ver mi orden", value("url"))), nil
	case "payment_status":
		if payload["total"] != nil && fmt.Sprint(payload["total"]) != "" {
			content := `<h2>¡Compra confirmada!</h2><p>Gracias por tu compra. Recibimos el pago de tu orden <strong>` + value("order_id") + `</strong>.</p>`
			if rawReceipt, ok := payload["receipt"]; ok && rawReceipt != nil {
				supportURL, _ := payload["support_url"].(string)
				encoded, err := json.Marshal(rawReceipt)
				if err == nil {
					var receipt PurchaseReceipt
					if json.Unmarshal(encoded, &receipt) == nil {
						content += renderPurchaseReceipt(value("order_id"), value("url"), supportURL, receipt)
						return "Compra confirmada · orden " + value("order_id"), wrapper(content), nil
					}
				}
			}
			// Messages already queued before this rollout keep their original format.
			if summary := fmt.Sprint(payload["items_summary"]); summary != "" && summary != "<nil>" {
				content += `<p><strong>Productos</strong><br>` + strings.ReplaceAll(value("items_summary"), "\n", "<br>") + `</p>`
			}
			if delivery := fmt.Sprint(payload["delivery_summary"]); delivery != "" && delivery != "<nil>" {
				content += `<p><strong>Entrega</strong><br>` + value("delivery_summary") + `</p>`
			}
			content += `<section style="border:1px solid #bbb;padding:16px;margin:20px 0"><p style="margin:0 0 8px;font-size:12px;text-transform:uppercase">Comprobante de pedido</p><p style="margin:0"><strong>Total pagado: ` + value("total") + `</strong></p><p style="margin:8px 0 0;font-size:12px;color:#666">Conservá esta constancia para consultas sobre tu compra, entrega o garantía. Indicá el número de orden. No válido como factura fiscal: Selecto debe emitir y entregar la factura o ticket fiscal por separado.</p></section>`
			if supportURL, ok := payload["support_url"].(string); ok && supportURL != "" {
				content += `<p><a href="` + html.EscapeString(supportURL) + `">Contactar a Posventa</a></p>`
			}
			return "Compra confirmada · orden " + value("order_id"), wrapper(content + button("Ver detalle y entrega", value("url"))), nil
		}
		return "Actualización de pago de la orden " + value("order_id"), wrapper(`<h2>Estado del pago: ` + value("status_label") + `</h2><p>Orden ` + value("order_id") + `.</p>` + button("Consultar orden", value("url"))), nil
	case "shipment_status":
		content := `<h2>Tu entrega está ` + value("status_label") + `</h2><p>Orden ` + value("order_id") + `.</p>`
		if payload["tracking_url"] != nil && fmt.Sprint(payload["tracking_url"]) != "" {
			content += button("Seguir envío", value("tracking_url"))
		}
		content += button("Ver detalle", value("url"))
		return "Actualización de entrega de la orden " + value("order_id"), wrapper(content), nil
	case "account_exists":
		content := `<h2>Ya tenés una cuenta</h2><p>Alguien intentó crear una cuenta Selecto con este email, pero ya está registrado. Si fuiste vos, iniciá sesión (también podés entrar con Google si la creaste así) o recuperá tu contraseña.</p><p>Si no fuiste vos, ignorá este mensaje: tu cuenta no cambió.</p>`
		return "Ya tenés una cuenta Selecto", wrapper(content + button("Iniciar sesión", value("login_url")) + button("Recuperar contraseña", value("reset_url"))), nil
	case "newsletter_unsubscribe":
		return "Confirmá la baja de novedades Selecto", wrapper(`<h2>Confirmá tu baja</h2><p>Recibimos una solicitud para dejar de recibir novedades comerciales. El enlace vence en 30 minutos.</p>` + button("Confirmar baja", value("url"))), nil
	case "withdrawal_ack":
		content := `<h2>Recibimos tu solicitud</h2><p>Tu solicitud de arrepentimiento quedó registrada con el código <strong>` + value("public_code") + `</strong>.</p><p>Conservá este código como constancia. No necesitás crear una cuenta ni realizar otro trámite para dejar registrada la solicitud.</p><p>Referencia de orden: ` + value("order_reference") + `</p>`
		return "Constancia de solicitud de arrepentimiento Selecto", wrapper(content + button("Consultar información", value("url"))), nil
	case "withdrawal_update":
		content := `<h2>Actualización de tu solicitud</h2><p>La gestión de tu solicitud <strong>` + value("public_code") + `</strong> figura ` + value("status_label") + `.</p><p>Conservá el código como referencia para cualquier consulta.</p>`
		return "Actualización de solicitud de arrepentimiento Selecto", wrapper(content), nil
	case "payment_review_alert":
		// Internal alert for store operators; never sent to customers.
		content := `<h2>Pago para revisar</h2><p>Recibimos un pago aprobado que no se pudo aplicar a la orden <strong>` + value("order_id") + `</strong>. El cliente puede estar cobrado sin compra confirmada.</p>` +
			`<p><strong>Motivo:</strong> ` + value("reason_label") + `<br><strong>Estado de la orden:</strong> ` + value("order_status") + `<br><strong>Pago:</strong> ` + value("payment_reference") + `<br><strong>Monto informado:</strong> ` + value("amount") + `</p>` +
			`<p>Revisá el caso en el backoffice y resolvelo (confirmar la venta o devolver el dinero). La orden no cambió de estado ni se descontó stock.</p>`
		return "Pago para revisar · orden " + value("order_id"), wrapper(content + button("Abrir backoffice", value("url"))), nil
	default:
		return "", "", fmt.Errorf("unknown email template %q", template)
	}
}
