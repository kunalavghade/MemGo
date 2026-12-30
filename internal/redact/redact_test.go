package redact_test

import (
	"testing"

	"github.com/kunalavghade/MemGo/internal/redact"
)

func TestMask(t *testing.T) {
	masker := redact.NewMasker()
	for input, want := range map[string]string{
		"write to jane.doe+x@mail.example.co.uk today": "write to [EMAIL] today",
		"card 4111 1111 1111 1111 expires soon":        "card [CARD] expires soon",
		"order 4111 1111 1111 1112 shipped":            "order 4111 1111 1111 1112 shipped",
		"ssn 078-05-1120":                              "ssn [SSN]",
		"call +91 98765 43210 or (415) 555-0132":       "call [PHONE] or [PHONE]",
		"call 415-555-0132 or 9876543210":              "call [PHONE] or [PHONE]",
		"key sk-abcdefghijklmnop1234":                  "key [SECRET]",
		"met on 2023-05-08 at 10:30, paid 12500":       "met on 2023-05-08 at 10:30, paid 12500",
		"version 1.2.3 build 20230508 and port 5432":   "version 1.2.3 build 20230508 and port 5432",
	} {
		if got := masker.Mask(input); got != want {
			t.Errorf("%q: got %q want %q", input, got, want)
		}
	}
}

func TestNilMaskerKeepsText(t *testing.T) {
	var masker *redact.Masker
	if got := masker.Mask("a@b.com"); got != "a@b.com" {
		t.Fatalf("got %q", got)
	}
}
