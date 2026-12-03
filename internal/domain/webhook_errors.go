package domain

import "fmt"

const (
	WebhookErrorInvalidURL     = "webhook URL is invalid"
	WebhookErrorInvalidHeaders = "webhook headers are invalid"
	WebhookErrorNetworkPolicy  = "webhook URL blocked by network policy"
	WebhookErrorTimeout        = "webhook request timed out"
	WebhookErrorCanceled       = "webhook request canceled"
	WebhookErrorTLS            = "webhook TLS handshake failed"
	WebhookErrorDNS            = "webhook DNS lookup failed"
	WebhookErrorNetwork        = "webhook network request failed"
)

// SafeErrorMessage returns only fixed messages and numeric HTTP statuses.
// Historical or unrecognized errors may contain receiver-controlled strings.
func (d WebhookDelivery) SafeErrorMessage() string {
	switch {
	case d.Success:
		return ""
	case d.StatusCode >= 300 && d.StatusCode < 400:
		return fmt.Sprintf("webhook endpoint returned redirect HTTP %d", d.StatusCode)
	case d.StatusCode >= 100 && d.StatusCode <= 599:
		return fmt.Sprintf("webhook endpoint returned HTTP %d", d.StatusCode)
	}
	switch d.ErrorMessage {
	case WebhookErrorInvalidURL, WebhookErrorInvalidHeaders, WebhookErrorNetworkPolicy, WebhookErrorTimeout,
		WebhookErrorCanceled, WebhookErrorTLS, WebhookErrorDNS:
		return d.ErrorMessage
	default:
		return WebhookErrorNetwork
	}
}
