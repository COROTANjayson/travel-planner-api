package expenses

import "testing"

func TestDefaultCurrency(t *testing.T) {
	for zone, want := range map[string]string{
		"Asia/Tokyo": "JPY", "Australia/Perth": "AUD",
		"Asia/Dubai": "PHP", // unsupported there
	} {
		if got := DefaultCurrency(zone); got != want {
			t.Errorf("%s: %s, want %s", zone, got, want)
		}
	}
	for zone, code := range zoneCurrencies {
		if !supported(code) {
			t.Errorf("%s starts in %s, which costs can't use", zone, code)
		}
	}
}
