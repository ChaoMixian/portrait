//go:build (!darwin && !windows) || ios

package i18n

func detectSystem() string {
	return envLocale()
}
