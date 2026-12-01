package ktf

import "testing"

func TestNativeMemoryStreamHasAnIndependentReadCursor(t *testing.T) {
	p := newTestNativePlatform(t, nil)
	query := servedSlot(t, p, NativeEntryObject, nativeObjectQueryInterface)
	surface := nativeInterfaceSurface(0x0100100c)
	set := servedSlot(t, p, surface, 0x14)
	read := servedSlot(t, p, surface, 0x0c)
	slot, err := p.client.Allocate(4)
	if err != nil {
		t.Fatal(err)
	}
	makeStream := func(data string) uint32 {
		nativeCall(t, query, 0, 0x0100100c, slot)
		obj, err := p.client.ReadWord(slot)
		if err != nil {
			t.Fatal(err)
		}
		nativeCall(t, set, obj, nativeString(t, p, data), uint32(len(data)), 0)
		return obj
	}
	first, second := makeStream("abc"), makeStream("xyz")
	if first == second {
		t.Fatal("separate streams shared an object")
	}
	buf, err := p.client.Allocate(8)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		obj, n uint32
		want   string
	}{{first, 2, "ab"}, {second, 1, "x"}, {first, 7, "c"}, {first, 7, ""}, {second, 2, "yz"}} {
		if n := nativeCall(t, read, tc.obj, buf, tc.n); int(n) != len(tc.want) || string(nativeRead(t, p, buf, int(n))) != tc.want {
			t.Fatalf("read %d bytes, want %q", n, tc.want)
		}
	}
	nativeCall(t, servedSlot(t, p, surface, 4), first)
	if _, ok := p.client.blocks[first]; ok {
		t.Fatal("released stream is still allocated")
	}
}
