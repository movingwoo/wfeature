package detect_test

import (
	"strings"
	"testing"

	"github.com/movingwoo/wfeature/internal/platform/detect"
)

func TestEZJavaCarrierAndInstalledPackage(t *testing.T) {
	const jad = "MicroEdition-Profile: MIDP-1.0\r\r\nMicroEdition-Configuration: CLDC-1.0\nMIDlet-Jar-URL: http://carrier.invalid/ezjava/apps/download.jar\n"
	for _, tc := range []struct {
		name, descriptor, jar, data string
		accepted                    bool
	}{
		{"installed", "DESC.jad", "0.jar", jad, true},
		{"numbered install", "DESC.jad", "1.jar", jad, true},
		{"wrapped", "backup/DESC.jad", "backup/0.jar", jad, true},
		{"unrelated download", "DESC.jad", "0.jar", strings.Replace(jad, "/ezjava/", "/jars/", 1), false},
		{"nested sibling", "backup/DESC.jad", "0.jar", jad, false},
		{"unpaired", "DESC.jad", "other.jar", jad, false},
		{"missing number", "DESC.jad", ".jar", jad, false},
		{"unsafe path", "../DESC.jad", "../0.jar", jad, false},
		{"oversized descriptor", "DESC.jad", "0.jar", jad + strings.Repeat(" ", 65536), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := buildZIP(t, map[string][]byte{tc.descriptor: []byte(tc.data), tc.jar: nil})
			p, err := detect.Archive(data)
			if err != nil || (p == detect.LGT) != tc.accepted || detect.IsEZJavaArchive(data) != tc.accepted {
				t.Errorf("carrier = %q, err = %v, want ezJava %v", p, err, tc.accepted)
			}
		})
	}
	t.Run("multiple numbered jars", func(t *testing.T) {
		data := buildZIP(t, map[string][]byte{"DESC.jad": []byte(jad), "0.jar": nil, "1.jar": nil})
		if detect.IsEZJavaArchive(data) {
			t.Fatal("ambiguous installation accepted")
		}
	})
}
