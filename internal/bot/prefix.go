package bot

import (
	"slices"
	"strings"
)

// parsePrefix splits a leading "@model:effort" token (either part optional, known values only) off text.
func parsePrefix(text string) (model, effort, rest string, ok bool) {
	tok, rest, _ := strings.Cut(text, " ")
	if !strings.HasPrefix(tok, "@") {
		return "", "", "", false
	}
	model, effort, _ = strings.Cut(strings.ToLower(tok[1:]), ":")
	if model == "" && effort == "" || model != "" && !slices.Contains(models, model) || effort != "" && !slices.Contains(efforts, effort) {
		return "", "", "", false
	}
	return model, effort, strings.TrimSpace(rest), true
}
