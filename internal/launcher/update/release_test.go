package update

import (
	"strings"
	"testing"
)

func TestDesktopRelease(t *testing.T) {
	sum := strings.Repeat("ac", 32)
	manifest := sum + "  wfeature-0.10.0-android-arm64.apk\n" +
		sum + "  wfeature-0.10.0-linux-amd64.tar.gz\n" +
		sum + " *wfeature-0.10.0-windows-amd64.zip\r\n"
	for _, test := range []struct {
		system, arch, name string
	}{
		{"linux", "amd64", "wfeature-0.10.0-linux-amd64.tar.gz"},
		{"windows", "amd64", "wfeature-0.10.0-windows-amd64.zip"},
	} {
		got, err := latest(manifest, test.system, test.arch)
		if err != nil || got.name != test.name || got.version != "0.10.0" || got.sum[31] != 0xac {
			t.Fatalf("%s: %+v, %v", test.system, got, err)
		}
	}

	line := sum + "  wfeature-0.10.0-linux-amd64.tar.gz\n"
	for _, invalid := range []string{
		"", line + line, line + strings.ReplaceAll(line, "0.10", "0.11"),
		strings.ReplaceAll(line, "linux", "darwin"), strings.ReplaceAll(line, "amd64", "arm64"),
		strings.ReplaceAll(line, "wfeature-", "../wfeature-"), strings.ReplaceAll(line, "tar.gz", "zip"),
		strings.ReplaceAll(line, "0.10.0", "0.10.0-rc1"), strings.ReplaceAll(line, "0.10", "0/10"),
		line[1:], "x" + line[1:],
	} {
		if _, err := latest(invalid, "linux", "amd64"); err == nil {
			t.Errorf("accepted manifest %q", invalid)
		}
	}
}

func TestOnlyUpgradeToANewerStableVersion(t *testing.T) {
	for _, test := range []struct {
		current, next string
		want          bool
	}{
		{"0.9.9", "0.10.0", true},
		{"0.10.0", "0.10.1", true},
		{"1.0.0", "0.99.0", false},
		{"0.10.1", "0.10.1", false},
		{"0.10.1-pre02", "0.10.1", true},
		{"0.10.1-rc1", "0.10.0", false},
	} {
		if got := newer(test.current, test.next); got != test.want {
			t.Errorf("current %s, latest %s: upgrade=%v", test.current, test.next, got)
		}
	}
	for _, invalid := range []string{"dev", "ci", "0.0.0-dev", "v1.0.0", "1.02.0", "1.2", "1.2.3.4", "1.2.3/x", "1.2.-3", "1.2.3-pre", strings.Repeat("1", 40) + ".0.0"} {
		if _, ok := parseVersion(invalid); ok {
			t.Errorf("accepted %q as a stable version", invalid)
		}
	}
}
