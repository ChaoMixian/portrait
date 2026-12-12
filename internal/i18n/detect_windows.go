//go:build windows

package i18n

import "golang.org/x/sys/windows"

func detectSystem() string {
	if tag := envLocale(); tag != "" {
		return tag
	}
	langs, err := windows.GetUserPreferredUILanguages(windows.MUI_LANGUAGE_NAME)
	if err != nil || len(langs) == 0 {
		return ""
	}
	return langs[0]
}
