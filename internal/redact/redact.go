package redact

import (
	"regexp"
	"strings"
)

type rule struct {
	pattern *regexp.Regexp
	label   string
	accepts func(match string) bool
}

type Masker struct {
	rules []rule
}

func NewMasker() *Masker {
	return &Masker{rules: []rule{
		{pattern: regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----`), label: "[SECRET]"},
		{pattern: regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_-]{16,}|gh[pousr]_[A-Za-z0-9]{30,}|AKIA[0-9A-Z]{16}|xox[abpr]-[A-Za-z0-9-]{10,}|eyJ[\w-]{8,}\.[\w-]{8,}\.[\w-]+)`), label: "[SECRET]"},
		{pattern: regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}`), label: "[EMAIL]"},
		{pattern: regexp.MustCompile(`\b\d(?:[ -]?\d){12,18}\b`), label: "[CARD]", accepts: isCardNumber},
		{pattern: regexp.MustCompile(`\b\d{3}-\d{2}-\d{4}\b`), label: "[SSN]"},
		{pattern: regexp.MustCompile(`\+\d{1,3}(?:[ .-]?\(?\d{2,5}\)?){2,5}\b`), label: "[PHONE]"},
		{pattern: regexp.MustCompile(`(?:\(\d{3}\) ?|\b\d{3}[ .-])\d{3}[ .-]\d{4}\b`), label: "[PHONE]"},
		{pattern: regexp.MustCompile(`\b[6-9]\d{4}[ -]?\d{5}\b`), label: "[PHONE]"},
	}}
}

func (m *Masker) Mask(text string) string {
	if m == nil {
		return text
	}
	for _, r := range m.rules {
		text = r.pattern.ReplaceAllStringFunc(text, func(match string) string {
			if r.accepts != nil && !r.accepts(match) {
				return match
			}
			return r.label
		})
	}
	return text
}

func isCardNumber(match string) bool {
	digits := strings.NewReplacer(" ", "", "-", "").Replace(match)
	sum := 0
	for i := range digits {
		digit := int(digits[len(digits)-1-i] - '0')
		if i%2 == 1 {
			digit *= 2
			if digit > 9 {
				digit -= 9
			}
		}
		sum += digit
	}
	return sum%10 == 0
}
