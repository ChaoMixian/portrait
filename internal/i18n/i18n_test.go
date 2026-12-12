package i18n

import "testing"

func TestNormalizeAndTranslate(t *testing.T) {
	for tag, want := range map[string]string{
		"zh_CN.UTF-8": ZhCN,
		"zh-Hans-CN":  ZhCN,
		"en-GB":       EnUS,
		"":            EnUS,
		"ja-JP":       EnUS,
	} {
		if got := Normalize(tag); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", tag, got, want)
		}
	}
	prev := Current()
	defer Set(prev)

	Set(EnUS)
	if got := T("status.online", 3, 5); got != "3/5 online" {
		t.Fatalf("en status.online = %q", got)
	}
	if !Set("zh-CN") {
		t.Fatal("Set should report a change from en-US to zh-CN")
	}
	if got := T("tray.tunActive", "utun10"); got != "TUN 虚拟网卡（已开启 · utun10）" {
		t.Fatalf("zh tray.tunActive = %q", got)
	}
	if got := T("missing.key"); got != "missing.key" {
		t.Fatalf("missing key fallback = %q", got)
	}
	for key := range catalogs[EnUS] {
		if _, ok := catalogs[ZhCN][key]; !ok {
			t.Errorf("zh-CN catalog missing %q", key)
		}
	}
}
