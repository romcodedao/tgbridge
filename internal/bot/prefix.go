package bot

import (
	"slices"
	"strings"
	"unicode"
)

// parsePrefix splits a leading "@model:effort" token (either part optional, known values only) off text.
func parsePrefix(text string) (model, effort, rest string, ok bool) {
	tok, rest := text, ""
	if i := strings.IndexFunc(text, unicode.IsSpace); i >= 0 {
		tok, rest = text[:i], text[i:]
	}
	if !strings.HasPrefix(tok, "@") {
		return "", "", "", false
	}
	model, effort, _ = strings.Cut(strings.ToLower(tok[1:]), ":")
	if model == "" && effort == "" || model != "" && !slices.Contains(models, model) || effort != "" && !slices.Contains(efforts, effort) {
		return "", "", "", false
	}
	return model, effort, strings.TrimSpace(rest), true
}
