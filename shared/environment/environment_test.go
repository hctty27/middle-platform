package environment

import "testing"

func TestNormalize(t *testing.T) {
	for _, tc := range []struct {
		in, want string
		ok       bool
	}{
		{"test", "test", true},
		{"review", "test", true},
		{"prod", "prod", true},
		{"test_review", "", false},
		{"", "", false},
		{"production", "", false},
		{"TEST", "", false},
	} {
		got, ok := Normalize(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("Normalize(%q) = %q, %v", tc.in, got, ok)
		}
	}
}

func TestEquivalent(t *testing.T) {
	if !Equivalent("review", "test") || !Equivalent("test", "review") ||
		Equivalent("review", "prod") || Equivalent("", "") {
		t.Fatal("unexpected environment equivalence")
	}
}
