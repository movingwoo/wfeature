package lgt

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/movingwoo/wfeature/internal/armcore"
)

func TestStdlibCopyPreservesOverlapsAndArguments(t *testing.T) {
	client := fixtureClient(t)
	data := make([]byte, 512)
	for i := range data {
		data[i] = byte(i)
	}
	base, err := client.allocateBytes(data)
	if err != nil {
		t.Fatal(err)
	}
	memory := client.core.Memory()
	for _, slot := range []uint32{stdlibMemcpy, stdlibMemmove} {
		for _, n := range []uint32{0, 1, 2, 4, 480} {
			for _, dst := range []uint32{0, 1} {
				src := 1 - dst
				if err := memory.Write(base, data); err != nil {
					t.Fatal(err)
				}
				expected := bytes.Clone(data)
				copy(expected[dst:dst+n], expected[src:src+n])
				state := armcore.NewContext()
				state.Registers[0], state.Registers[1], state.Registers[2] = base+dst, base+src, n
				thread := armcore.NewThread(state)
				if err := client.handleStdlibSVC(t.Context(), thread, slot); err != nil {
					t.Fatal(err)
				}
				got := make([]byte, len(data))
				if err := memory.Read(base, got); err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got, expected) || thread.Context() != state {
					t.Fatalf("slot %x copied %d bytes to offset %d incorrectly", slot, n, dst)
				}
			}
		}
	}
	for _, length := range []uint32{4, maxStdlibLength + 1} {
		state := armcore.NewContext()
		state.Registers[0], state.Registers[1], state.Registers[2] = base, ^uint32(0), length
		if err := client.handleStdlibSVC(t.Context(), armcore.NewThread(state), stdlibMemcpy); err == nil {
			t.Fatalf("accepted invalid source with length %d", length)
		}
	}
}

func BenchmarkStdlibCopy(b *testing.B) {
	client := &Client{core: armcore.NewCore(armcore.CoreOptions{})}
	if err := client.core.Memory().Map(0x1000, 0x1000, armcore.PermissionReadWrite); err != nil {
		b.Fatal(err)
	}
	for _, size := range []uint32{2, 32, 480} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			c := armcore.NewContext()
			c.Registers[0], c.Registers[1], c.Registers[2] = 0x1300, 0x1100, size
			td := armcore.NewThread(c)
			ctx := b.Context()
			b.ReportAllocs()
			for b.Loop() {
				if err := client.handleStdlibSVC(ctx, td, stdlibMemcpy); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
