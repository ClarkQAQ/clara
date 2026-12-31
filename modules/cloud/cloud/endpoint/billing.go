package endpoint

import (
	"strings"

	billing "clara/internal/selected/billing/cloud"
)

func (s *Context) BillingService() billing.Service {
	if s.Billing != nil {
		return *s.Billing
	}
	return billing.Service{DB: s.Auth.DB, Settings: s.Auth.Settings, Debug: s.Auth.Config.PaymentDebugEnabled, Currency: strings.ToUpper(strings.TrimSpace(s.Auth.Config.BillingCurrency))}
}
