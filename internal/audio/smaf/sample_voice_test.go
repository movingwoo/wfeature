package smaf

import (
	"bytes"
	"testing"
)

func sampleMessage(form, key, id byte, loop, end uint16) []byte {
	body := []byte{0x1f, 0x40, 0x79, 0x40, 8, 0xf0, 0xf0, 4, 0, 0, 0,
		byte(loop >> 8), byte(loop), byte(end >> 8), byte(end), id}
	msg := mobileVoiceMessage(form, 0x7d, 0, 2, key, body)
	msg[9] = 1
	return msg
}

func sampleBlock(form, id, tag byte, data ...byte) []byte {
	if form == 6 {
		data = packSevenBit(data)
	}
	return append(append([]byte{0x43, 0x79, form, 0x7f, 3, id, tag}, data...), 0xf7)
}

func drumSequence(key byte) []byte {
	return chunk("Mtsq", []byte{
		0, 0xb0, 0, 0x7d, 0, 0xc0, 2, 0, 0x90, key, 100, 8, 0, 0xff, 0x2f, 0,
	})
}

func TestSampleVoiceUsesOriginalDrumKeyAndLaterTrackBlock(t *testing.T) {
	for _, form := range []byte{6, 7} {
		def := sampleMessage(form, 18, 1, 5, 5)
		block := sampleBlock(form, 1, 0, 0x81, 0xf7, 0x72)
		events := Play(smafFile(mobileScore(mobileSetup(def), drumSequence(18)), mobileScore(mobileSetup(block))))
		notes := voiceNotes(events)
		if len(notes) != 1 || notes[0].Note != 18 || notes[0].MIDINote != 45 || notes[0].Value != 18 || notes[0].Program != 1 {
			t.Fatalf("form %d: notes %+v", form, notes)
		}
		want := []byte{2, 0x1f, 0x40, 1, 8, 0xf0, 0xf0, 4, 0, 0, 5, 0, 5, 0x81, 0xf7, 0x72}
		if got := voiceDefinitions(events)[1]; !bytes.Equal(got, want) || !ValidVoiceEncoding(got) {
			t.Fatalf("form %d: encoding %x", form, got)
		}
	}
}

func TestSampleVoiceRejectsBadDataWithoutLosingTheNote(t *testing.T) {
	def := sampleMessage(7, 38, 1, 6, 6)
	block := sampleBlock(7, 1, 0, 1, 2, 3)
	for name, messages := range map[string][][]byte{
		"missing":     {def},
		"wrong id":    {def, sampleBlock(6, 0, 0, 1, 2, 3)},
		"unknown ROM": {sampleMessage(7, 38, 0x87, 6, 6), block},
		"ambiguous":   {def, block, sampleBlock(6, 1, 0, 3, 2, 1)},
		"unsupported": {def, sampleBlock(6, 1, 2, 1, 2, 3)},
		"truncated":   {def, sampleBlock(7, 1, 0, 1, 2)},
		"reversed":    {sampleMessage(7, 38, 1, 5, 4), block},
		"bad packing": {def, {0x43, 0x79, 6, 0x7f, 3, 1, 0, 0, 1, 2, 0x80, 0xf7}},
	} {
		events := Play(smafFile(mobileScore(mobileSetup(messages...), drumSequence(38))))
		notes := voiceNotes(events)
		if len(notes) != 1 || notes[0].Program != 0 || len(voiceDefinitions(events)) != 0 {
			t.Errorf("%s: notes %+v", name, notes)
		}
	}
}

func TestSampleLoopAndInlineRedefinitionKeepTheirOwnBounds(t *testing.T) {
	first := sampleMessage(6, 0, 1, 2, 7)
	second := sampleMessage(7, 0, 1, 8, 8)
	first[5], second[5] = 0x7c, 0x7c
	setup := mobileSetup(sampleBlock(7, 1, 0, 0x12, 0x34, 0x55, 0x67), first)
	stream := []byte{0, 0xb0, 0, 0x7c, 0, 0xc0, 2, 0, 0x90, 60, 100, 20, 10, 0xf0, byte(len(second))}
	stream = append(stream, second...)
	stream = append(stream, 0, 0x90, 72, 100, 20, 0, 0xff, 0x2f, 0)
	events := Play(smafFile(mobileScore(setup, chunk("Mtsq", stream))))
	notes, defs := voiceNotes(events), voiceDefinitions(events)
	if len(notes) != 2 || notes[0].Program != 1 || notes[0].Value != 60 || notes[1].Program != 2 || notes[1].Value != 72 {
		t.Fatalf("voiced notes %+v", notes)
	}
	if len(defs) != 2 || !bytes.Equal(defs[1][9:13], []byte{0, 2, 0, 7}) || !bytes.Equal(defs[2][9:13], []byte{0, 8, 0, 8}) {
		t.Fatalf("definitions %x", defs)
	}
}

func TestSampleReplacementWithMissingBlockRetiresOnlyThatKey(t *testing.T) {
	first := sampleMessage(7, 38, 1, 6, 6)
	other := sampleMessage(7, 42, 1, 6, 6)
	missing := sampleMessage(7, 38, 2, 6, 6)
	setup := mobileSetup(sampleBlock(7, 1, 0, 0x12, 0x34, 0x55), first, other)
	stream := []byte{0, 0xb0, 0, 0x7d, 0, 0xc0, 2, 0, 0x90, 38, 100, 8, 10, 0xf0, byte(len(missing))}
	stream = append(stream, missing...)
	stream = append(stream, 0, 0x90, 38, 100, 8, 10, 0x90, 42, 100, 8, 0, 0xff, 0x2f, 0)
	events := Play(smafFile(mobileScore(setup, chunk("Mtsq", stream))))
	notes := voiceNotes(events)
	if len(notes) != 3 || notes[0].Program != 1 || notes[1].Program != 0 || notes[2].Program != 2 {
		t.Fatalf("voiced notes %+v", notes)
	}
}

func TestSampleBlocksRespectTimeAndCompressedSize(t *testing.T) {
	def := sampleMessage(7, 38, 1, 6, 6)
	block := sampleBlock(7, 1, 0, 0x12, 0x34, 0x55)
	stream := append([]byte{1, 0xf0, byte(len(block))}, block...)
	stream = append(stream, 0, 0xff, 0x2f, 0)
	events := Play(smafFile(mobileScore(mobileSetup(def), chunk("Mtsq", stream))))
	if len(voiceDefinitions(events)) != 0 {
		t.Fatal("adopted a late block")
	}

	for _, length := range []int{maxSampleBlockBytes, maxSampleBlockBytes + 1} {
		table := voiceTable{blocks: map[byte][]byte{1: make([]byte, length)}}
		_, encoded, ok := table.define(0, def)
		if ok != (length == maxSampleBlockBytes) || ok != ValidVoiceEncoding(encoded) {
			t.Fatalf("block length %d, defined %v", length, ok)
		}
		if _, _, ok := table.define(0, sampleMessage(7, 42, 1, 6, 6)); ok {
			t.Fatal("a second block and both headers exceeded the score budget")
		}
	}
}

func TestExtendedDrumPreservesIgnoreKeyOff(t *testing.T) {
	for _, form := range []byte{6, 7} {
		for id := byte(0x80); id <= 0x86; id++ {
			def := sampleMessage(form, 17, id, 0, 0)
			events := Play(smafFile(mobileScore(mobileSetup(def), drumSequence(17))))
			got := voiceDefinitions(events)[1]
			want := []byte{4, 0x1f, 0x40, 1, 8, 0xf0, 0xf0, 4, 0, id & 7}
			if !bytes.Equal(got, want) || !ValidVoiceEncoding(got) || DrumUsesKeyOff(got) {
				t.Fatalf("form %d, ROM %x: encoding %x", form, id, got)
			}
		}
	}
	for _, selector := range []byte{7, 15, 16, 128, 255} {
		if ValidVoiceEncoding([]byte{3, selector}) {
			t.Errorf("accepted reserved selector %x", selector)
		}
	}
}

func TestMobileDrumGatesKeepSeparateKeysOnTheSameMIDIKey(t *testing.T) {
	setup := mobileSetup(sampleMessage(7, 31, 0x80, 0, 0), sampleMessage(7, 47, 1, 6, 6),
		sampleBlock(7, 1, 0, 1, 2, 3))
	sequence := chunk("Mtsq", []byte{
		0, 0xb0, 0, 0x7d, 0, 0xc0, 2,
		0, 0x90, 31, 100, 8, 0, 0x90, 47, 100, 4, 0, 0xff, 0x2f, 0,
	})
	var keys []byte
	for _, event := range Play(smafFile(mobileScore(setup, sequence))) {
		if event.Type == EventNoteOn || event.Type == EventNoteOff {
			if event.Note == 31 && event.MIDINote != 47 {
				t.Fatalf("lost kit substitute %+v", event)
			}
			keys = append(keys, event.Note)
		}
	}
	if !bytes.Equal(keys, []byte{31, 47, 47, 31}) {
		t.Fatalf("drum on/off keys %v", keys)
	}
	plain := voiceNotes(Play(smafFile(mobileScore(sequence))))
	if len(plain) != 2 || plain[0].Note != 47 || plain[1].Note != 47 {
		t.Fatalf("ordinary kit notes %+v", plain)
	}
}

func TestROMDrumOnOrdinaryKeyUsesItsRegistersEvenWithALocalBlock(t *testing.T) {
	def := sampleMessage(7, 38, 0x81, 6, 6)
	copy(def[10:], []byte{0x4a, 0x38, 0, 0x80, 0x50, 0xd6, 0x92, 0x24, 0x11})
	events := Play(smafFile(mobileScore(mobileSetup(def, sampleBlock(7, 1, 0, 1, 2, 3)), drumSequence(38))))
	got := voiceDefinitions(events)[1]
	want := []byte{4, 0x4a, 0x38, 2, 0x50, 0xd6, 0x92, 0x24, 0x11, 1}
	if !bytes.Equal(got, want) || !ValidVoiceEncoding(got) || !DrumUsesKeyOff(got) || IsSampleVoice(got) {
		t.Fatalf("snare definition %x", got)
	}
	notes := voiceNotes(events)
	if len(notes) != 1 || notes[0].Note != 38 || notes[0].Program != 1 {
		t.Fatalf("snare notes %+v", notes)
	}
	for pos, bad := range map[int]byte{1: 0xff, 3: 4, 6: 0, 9: 7} {
		data := bytes.Clone(want)
		data[pos] = bad
		if ValidVoiceEncoding(data) {
			t.Fatalf("accepted invalid register at %d", pos)
		}
	}
	if ValidVoiceEncoding(want[:9]) || ValidVoiceEncoding(append(want, 0)) || !ValidVoiceEncoding([]byte{3, 9}) {
		t.Fatal("invalid drum layout accepted or saved selector rejected")
	}
}

func TestROMDrumWithoutUsableRegistersKeepsTheKitFallback(t *testing.T) {
	for _, key := range []byte{17, 38} {
		def := sampleMessage(7, key, 0x81, 0, 0)
		def[10], def[11] = 0, 0
		events := Play(smafFile(mobileScore(mobileSetup(def), drumSequence(key))))
		got := voiceDefinitions(events)[1]
		notes := voiceNotes(events)
		if len(notes) != 1 {
			t.Fatalf("key %d lost its hit", key)
		}
		if key == 17 && (!bytes.Equal(got, []byte{3, 9}) || notes[0].Program != 1) {
			t.Fatalf("lost extended selector: %x, %+v", got, notes)
		}
		if key == 38 && (got != nil || notes[0].Program != 0) {
			t.Fatalf("replaced the ordinary kit: %x, %+v", got, notes)
		}
	}
}

func TestSampleIgnoresPedalOnlyForValidLoopsWithoutSustain(t *testing.T) {
	data := []byte{2, 0x1f, 0x40, 0, 0, 0xf0, 0xf0, 0, 0, 0, 3, 0, 6, 1, 2, 3}
	for end := range len(data) {
		if SampleIgnoresPedal(data[:end]) {
			t.Fatalf("truncated patch of %d bytes ignored the pedal", end)
		}
	}
	for _, flags := range []byte{0, 2, 8, 10} {
		for loop := byte(0); loop <= 7; loop++ {
			data[4], data[10] = flags, loop
			if SampleIgnoresPedal(data) != (loop < 4 && flags&2 == 0) {
				t.Fatalf("wrong pedal behavior for flags %x, loop %d", flags, loop)
			}
		}
	}
}
