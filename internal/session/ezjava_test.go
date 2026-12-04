package session

import (
	"archive/zip"
	"bytes"
	"os"
	"testing"

	"github.com/movingwoo/wfeature/internal/backend"
)

func TestEZJavaSessionAndCheckpoint(t *testing.T) {
	jar, err := os.ReadFile("../platform/skt/testdata/canvas.jar")
	if err != nil {
		t.Fatal(err)
	}
	const jad = "MIDlet-1: Canvas,,CanvasMIDlet\r\r\nMIDlet-Name: Canvas\r\r\nMicroEdition-Profile: MIDP-1.0\nMicroEdition-Configuration: CLDC-1.0\nMIDlet-Jar-URL: http://carrier.invalid/ezjava/download.jar\nMIDletX-No-Command: true\nMIDletX-LCD-Size: 176,200\n"
	var data bytes.Buffer
	pack := zip.NewWriter(&data)
	for name, content := range map[string][]byte{"DESC.jad": []byte(jad), "0.jar": jar} {
		writer, err := pack.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = writer.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := pack.Close(); err != nil {
		t.Fatal(err)
	}
	prepared, err := PrepareArchive(data.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	summary := prepared.Summary()
	if summary.Platform != "lgt" || summary.MainClass != "CanvasMIDlet" || summary.SaveOwner == "" ||
		summary.ScreenWidth != 176 || summary.ScreenHeight != 200 {
		t.Fatalf("unexpected ezJava summary %+v", summary)
	}
	store := backend.NewDirectorySaveStore(t.TempDir())
	game, err := prepared.Start(t.Context(), Options{SaveStore: store})
	if err != nil {
		t.Fatal(err)
	}
	defer game.Close()
	dimensions, err := game.sktRuntime().VM.InvokeStatic("CanvasMIDlet", "dimensions", "()I")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := dimensions.Int32(); err != nil || got != 176200 {
		t.Fatalf("guest canvas = %d, %v", got, err)
	}
	if err := game.SendKey(t.Context(), KeyPress, '5'); err != nil {
		t.Fatal(err)
	}
	checkpoint, err := game.CaptureCheckpoint(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := backend.DecodeCheckpoint(checkpoint, backend.SaveIdentity(data.Bytes()))
	if err != nil || decoded.Variant != backend.CheckpointLGTEZJava {
		t.Fatalf("checkpoint variant %d: %v", decoded.Variant, err)
	}
	if err := game.LoadCheckpoint(t.Context(), data.Bytes(), checkpoint); err != nil {
		t.Fatal(err)
	}
	if game.Summary() != summary || len(game.HeldKeys()) != 1 {
		t.Fatalf("restored summary %+v, held keys %v", game.Summary(), game.HeldKeys())
	}
}
