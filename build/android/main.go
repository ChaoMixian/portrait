// Command android generates Portrait's native Android host and compatibility module.
package main

import (
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"portrait/build/internal/buildutil"
)

func main() {
	compatOnly := flag.Bool("compat", false, "generate only the Android dependency compatibility module")
	flag.Parse()
	if err := run(*compatOnly); err != nil {
		fmt.Fprintln(os.Stderr, "android:", err)
		os.Exit(1)
	}
}

func run(compatOnly bool) error {
	config, err := buildutil.Load("android")
	if err != nil {
		return err
	}
	if err = config.Initialize("android"); err != nil {
		return err
	}
	if !compatOnly {
		if err = prepare(config, os.Getenv("PORTRAIT_MAVEN_MIRROR")); err != nil {
			return err
		}
	}
	if err = prepareCompatibility(config); err != nil {
		return err
	}
	fmt.Println(filepath.Join(config.Output, "project"))
	return nil
}

func gradleString(value string) string {
	return "'" + strings.NewReplacer("\\", "\\\\", "'", "\\'", "\n", "\\n", "\r", "\\r").Replace(value) + "'"
}

func prepare(config buildutil.Config, mirror string) error {
	if !regexp.MustCompile("^[A-Za-z][[:alnum:]_]*(\\.[A-Za-z][[:alnum:]_]*)+$").MatchString(config.AppID) {
		return fmt.Errorf("invalid Android application ID %q", config.AppID)
	}
	if mirror != "" {
		parsed, err := url.Parse(mirror)
		if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil {
			return fmt.Errorf("PORTRAIT_MAVEN_MIRROR must be an HTTPS URL without credentials")
		}
	}
	project := filepath.Join(config.Output, "project")
	if err := buildutil.CopyTree(filepath.Join(config.Wails, "android"), project); err != nil {
		return err
	}
	icons, err := filepath.Glob(filepath.Join(project, "app/src/main/res/mipmap-*/*.png"))
	if err != nil {
		return err
	}
	for _, icon := range icons {
		if err = buildutil.CopyFile(filepath.Join(config.Root, "brand/icon-512.png"), icon); err != nil {
			return err
		}
	}
	java := filepath.Join(project, "app/src/main/java/com/wails/app")
	if err = buildutil.CopyGlob(filepath.Join(config.Root, "internal/mobile/android/*.java"), java); err != nil {
		return err
	}
	if err = buildutil.PatchFile(filepath.Join(java, "MainActivity.java"), "WebSettings.MIXED_CONTENT_NEVER_ALLOW", "WebSettings.MIXED_CONTENT_ALWAYS_ALLOW", 1); err != nil {
		return err
	}
	share, err := os.ReadFile(filepath.Join(config.Root, "internal/mobile/android/share-file.java.txt"))
	if err != nil {
		return err
	}
	marker := "String text = opts.optString(\"text\", \"\");"
	if err = buildutil.PatchFile(filepath.Join(java, "WailsBridge.java"), marker, string(share)+"\n                "+marker, 1); err != nil {
		return err
	}
	manifest, err := os.ReadFile(filepath.Join(config.Root, "build/android/AndroidManifest.xml"))
	if err != nil {
		return err
	}
	manifestText, err := buildutil.ReplaceExact(string(manifest), "PORTRAIT_APP_ID", config.AppID, 1)
	if err != nil {
		return err
	}
	files := map[string]string{
		"app/src/main/AndroidManifest.xml":                 manifestText,
		"app/src/main/res/xml/file_paths.xml":              "<paths><cache-path name=\"captures\" path=\"captures/\"/><files-path name=\"exports\" path=\"exports/\"/></paths>\n",
		"app/src/main/res/xml/network_security_config.xml": "<network-security-config>\n <base-config cleartextTrafficPermitted=\"false\"/>\n <domain-config cleartextTrafficPermitted=\"true\"><domain>127.0.0.1</domain></domain-config>\n</network-security-config>\n",
	}
	for path, contents := range files {
		if err = buildutil.WriteFile(filepath.Join(project, path), []byte(contents), 0644); err != nil {
			return err
		}
	}
	for _, patch := range [][2]string{
		{"applicationId = \"com.wails.app\"", "applicationId = " + gradleString(config.AppID)},
		{"minSdk = 21", "minSdk = 26"},
		{"versionCode = 1", "versionCode = " + config.Build},
		{"versionName = \"1.0\"", "versionName = " + gradleString(config.Version)},
	} {
		if err = buildutil.PatchFile(filepath.Join(project, "app/build.gradle"), patch[0], patch[1], 1); err != nil {
			return err
		}
	}
	if mirror != "" {
		if err = buildutil.PatchFile(filepath.Join(project, "settings.gradle"), "repositories {", "repositories {\n        maven { url "+gradleString(mirror)+" }", 2); err != nil {
			return err
		}
	}
	return os.Chmod(filepath.Join(project, "gradlew"), 0755)
}
