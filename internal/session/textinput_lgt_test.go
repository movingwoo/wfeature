package session

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/movingwoo/wfeature/internal/backend"
	"golang.org/x/text/unicode/norm"
)

func TestLGTTextInputRoundTripThroughPlatformNeutralSession(t *testing.T) {
	archive, err := os.ReadFile(filepath.Join("..", "platform", "lgt", "testdata", "text-input.zip"))
	if err != nil {
		t.Fatal(err)
	}
	running, err := Start(t.Context(), archive, Options{
		DisableAuthentication: true,
		SaveStore:             backend.NewDirectorySaveStore(t.TempDir()),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(running.Close)

	input, err := running.TextInput(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if input.Text != "" || input.MaxLength != 16 || input.Multiline || input.Password || input.InputMode != "text" {
		t.Fatalf("initial LGT text input = %+v", input)
	}
	const committed = "한글 이름 ABC"
	if err := input.Commit(t.Context(), committed); err != nil {
		t.Fatal(err)
	}
	reopened, err := running.TextInput(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Text != committed {
		t.Fatalf("reopened LGT text = %q, want %q", reopened.Text, committed)
	}
	full := strings.Repeat("\ud55c", reopened.MaxLength)
	for _, invalid := range []string{"\u1112", norm.NFD.String("\ub620"), norm.NFD.String(full + "\uae00")} {
		if err := reopened.Commit(t.Context(), invalid); !errors.Is(err, backend.ErrInvalidTextInput) {
			t.Fatalf("invalid spelling or length %q: got %v", invalid, err)
		}
	}
	if err := reopened.Commit(t.Context(), norm.NFD.String(full)); err != nil {
		t.Fatal(err)
	}
	reopened, err = running.TextInput(t.Context())
	if err != nil || reopened.Text != full {
		t.Fatalf("guest field at its syllable limit = %+v, %v", reopened, err)
	}
}
