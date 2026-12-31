package billingapi

import (
	"context"
	"errors"
	"net/http"

	v1 "clara/internal/rpc/cloud/v1"
	billing "clara/internal/selected/billing/cloud"
	"clara/internal/selected/billing/cloud/payment"
	"clara/internal/selected/cloud/cloud/endpoint"
	"connectrpc.com/connect"
)

func (s BillingAPI) checkoutService(ctx context.Context) billing.Service {
	service := s.BillingService()
	service.Origin = endpoint.RequestWebOrigin(ctx)
	return service
}

func wireApplication(a billing.Application) *v1.PaymentApplication {
	return &v1.PaymentApplication{Id: a.ID, Provider: a.Provider, Name: a.Name, AppId: a.AppID, SellerId: a.SellerID,
		Sandbox: a.Sandbox, Enabled: a.Enabled, Current: a.Current, Revision: a.Revision, Configured: a.Configured}
}

func (s BillingAPI) ListPaymentApplications(ctx context.Context, req *connect.Request[v1.ListPaymentApplicationsRequest]) (*connect.Response[v1.ListPaymentApplicationsResponse], error) {
	if _, err := s.Admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	service := s.checkoutService(ctx)
	rows, err := service.Applications(ctx)
	if err != nil {
		return nil, s.BillingError(ctx, err)
	}
	out := &v1.ListPaymentApplicationsResponse{NotifyUrl: service.NotifyURL()}
	out.Applications = endpoint.AppendMapped(out.Applications, rows, wireApplication)
	return privateBillingResponse(out), nil
}

func (s BillingAPI) PutPaymentApplication(ctx context.Context, req *connect.Request[v1.PutPaymentApplicationRequest]) (*connect.Response[v1.PutPaymentApplicationResponse], error) {
	actor, err := s.AdminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	m := req.Msg.Application
	if m == nil {
		return nil, s.BillingError(ctx, billing.ErrInvalid)
	}
	a, err := s.BillingService().PutApplication(ctx, actor, billing.Application{
		ID: m.Id, Provider: m.Provider, Name: m.Name, AppID: m.AppId, SellerID: m.SellerId,
		Sandbox: m.Sandbox, Enabled: m.Enabled, Current: m.Current, Revision: m.Revision,
	}, req.Msg.PrivateKey, req.Msg.PublicKey)
	if err != nil {
		return nil, s.BillingError(ctx, err)
	}
	return privateBillingResponse(&v1.PutPaymentApplicationResponse{Application: wireApplication(a)}), nil
}

func (s BillingAPI) ManageBillingPayment(ctx context.Context, req *connect.Request[v1.ManageBillingPaymentRequest]) (*connect.Response[v1.ManageBillingPaymentResponse], error) {
	user, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	order, err := s.checkoutService(ctx).ManagePayment(ctx, user.ID, req.Msg.Id, req.Msg.Action)
	if errors.Is(err, payment.ErrResponse) {
		err = billing.ErrPaymentUnknown
	}
	if err != nil {
		return nil, s.BillingError(ctx, err)
	}
	s.orderChanged(order)
	return privateBillingResponse(&v1.ManageBillingPaymentResponse{Order: wireOrder(order), RedirectUrl: order.RedirectURL}), nil
}

func (s BillingAPI) NotifyPayment(w http.ResponseWriter, r *http.Request) {
	o, err := s.BillingService().NotifyPayment(r)
	if err != nil {
		http.Error(w, "failure", http.StatusBadRequest)
		return
	}
	s.orderChanged(o)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("success"))
}
