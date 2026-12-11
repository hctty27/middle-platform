package service

import (
	"errors"
	"testing"

	"hitall.com/middle-platform/sdk-core/internal/model"
)

func TestCallbackDetailsMatchRegistration(t *testing.T) {
	order := model.Order{Amount: 600, Attach: "purchase"}
	cases := []struct {
		name      string
		callback  model.PaymentCallback
		wantError bool
	}{
		{"match", model.PaymentCallback{Amount: 600, Attach: "purchase"}, false},
		{"amount mismatch", model.PaymentCallback{Amount: 100, Attach: "purchase"}, false},
		{"attach mismatch", model.PaymentCallback{Amount: 600, Attach: "other"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateCallbackDetails(order, tc.callback)
			if tc.wantError && !errors.Is(err, model.ErrOrderConflict) {
				t.Fatalf("expected order conflict: %v", err)
			}
			if !tc.wantError && err != nil {
				t.Fatalf("matching registration rejected: %v", err)
			}
		})
	}
}

func TestCallbackManualFulfillmentPolicy(t *testing.T) {
	order := model.Order{Amount: 100, Attach: "purchase"}
	for _, tc := range []struct { amount int64; attach string; enabled bool; manual bool; wantError bool }{
		{100, "purchase", true, false, false},
		{30, "purchase", true, true, false},
		{30, "purchase", false, false, false},
		{100, "purchase", false, false, false},
		{0, "purchase", false, false, true},
		{-1, "purchase", false, false, true},
		{101, "purchase", false, true, false},
		{101, "purchase", true, true, false},
		{30, "changed", false, false, true},
	} {
		err := validateCallbackDetails(order, model.PaymentCallback{Amount: tc.amount, Attach: tc.attach})
		if (err != nil) != tc.wantError { t.Fatalf("amount policy %+v: %v", tc, err) }
		if err == nil && model.RequiresManualFulfillment(order.Amount, tc.amount, tc.enabled) != tc.manual { t.Fatalf("manual policy %+v",tc) }
	}
}
