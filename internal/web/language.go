package web

import (
	"fmt"
	"strings"

	"golang.org/x/text/language"
)

const DefaultLanguage = "zh-CN"

// Language normalizes one BCP 47 tag. Never pass unvalidated request
// strings to HTTP headers, provider-specific settings or a browser profile.
func Language(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultLanguage, nil
	}
	tag, err := language.Parse(raw)
	base, _, _ := tag.Raw()
	if len(raw) > 35 || err != nil || base.String() == "und" {
		return "", fmt.Errorf("expected one BCP 47 language tag")
	}
	return tag.String(), nil
}

func AcceptLanguage(tag string) string {
	base, _, full := strings.Cut(tag, "-")
	if full {
		return tag + "," + base + ";q=0.9"
	}
	return tag
}
