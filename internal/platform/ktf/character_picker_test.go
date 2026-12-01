package ktf

import (
	"errors"
	"testing"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/jvm"
)

func TestCharacterPickerAlphabetAndPadding(t *testing.T) {
	for _, s := range []string{"", "A", " A B ", "VWXYZ"} {
		cells, err := pickerValue(s)
		if err != nil || len(cells) != pickerCells {
			t.Fatalf("pickerValue(%q): %v, %v", s, cells, err)
		}
		for i, cell := range cells {
			want := byte(' ')
			if i < len(s) {
				want = s[i]
			}
			if cell != jvm.IntValue(int32(want)) {
				t.Fatalf("pickerValue(%q)[%d] = %v", s, i, cell)
			}
		}
	}
	for _, s := range []string{"ABCDEF", "@", "[", "a", "0", "\ud55c", "\n"} {
		if _, err := pickerValue(s); !errors.Is(err, backend.ErrInvalidTextInput) {
			t.Fatalf("pickerValue(%q): %v", s, err)
		}
	}
}
