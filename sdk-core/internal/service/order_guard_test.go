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
		{"amount mismatch", model.PaymentCallback{Amount: 100, Attach: "purchase"}, true},
		{"attach mismatch", model.PaymentCallback{Amount: 600, Attach: "other"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateCallbackDetails(order, tc.callback, true)
			if tc.wantError && !errors.Is(err, model.ErrOrderConflict) {
				t.Fatalf("expected order conflict: %v", err)
			}
			if !tc.wantError && err != nil {
				t.Fatalf("matching registration rejected: %v", err)
			}
		})
	}
}

func TestCallbackDiscountAmount(t *testing.T) {
	order := model.Order{Amount: 100, Attach: "purchase"}
	for _, tc := range []struct { amount int64; attach string; enabled bool; wantError bool }{
		{100, "purchase", true, false},
		{30, "purchase", true, true},
		{30, "purchase", false, false},
		{100, "purchase", false, false},
		{0, "purchase", false, true},
		{-1, "purchase", false, true},
		{101, "purchase", false, true},
		{30, "changed", false, true},
	} {
		err := validateCallbackDetails(order, model.PaymentCallback{Amount: tc.amount, Attach: tc.attach}, tc.enabled)
		if (err != nil) != tc.wantError { t.Fatalf("amount policy %+v: %v", tc, err) }
	}
}
