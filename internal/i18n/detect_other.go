//go:build !darwin && !windows

package i18n

func detectSystem() string {
	return envLocale()
}
