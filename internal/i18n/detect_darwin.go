//go:build darwin && !ios

package i18n

import (
	"os/exec"
	"strings"
)

func detectSystem() string {
	if tag := envLocale(); tag != "" {
		return tag
	}
	out, err := exec.Command("defaults", "read", "-g", "AppleLanguages").Output()
	if err != nil {
		return ""
	}
	for _, field := range strings.FieldsFunc(string(out), func(r rune) bool {
		return r == '(' || r == ')' || r == ',' || r == '"' || r == '\n' || r == ' '
	}) {
		if field != "" {
			return field
		}
	}
	return ""
}
