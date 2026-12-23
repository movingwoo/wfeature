package webhost

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"

	"github.com/movingwoo/wfeature/internal/audio/smaf"
)

func TestStreamFeatureNegotiationNeedsOwnershipAndTheStream(t *testing.T) {
	for _, test := range []struct {
		value     string
		ownership bool
		protocol  int
		want      bool
	}{
		{"1", true, protocolStream, true},
		{"1", false, protocolStream, false},
		{"1", true, protocolPictures, false},
		{"", true, protocolStream, false},
		{"yes", true, protocolStream, false},
	} {
		if got := negotiatedStreamFeature(test.value, test.ownership, test.protocol); got != test.want {
			t.Errorf("negotiatedStreamFeature(%q, %t, %d) = %t", test.value, test.ownership, test.protocol, got)
		}
	}
}

func TestStreamAudioDefinesEachVoiceOnceAndNamesItsSlot(t *testing.T) {
	collector := &audioCollector{}
	voice := []byte{1, 0, 0, 1}
	collector.AudioEvent(3, smaf.Event{Type: smaf.EventVoice, Program: 7, SysEx: voice})
	voice[0] = 9 // The collector owns a copy; the timeline's bytes may change.
	collector.AudioEvent(3, smaf.Event{Type: smaf.EventNoteOn, Channel: 9, Note: 36, Velocity: 90, Program: 7, Value: 39})
	collector.AudioEvent(3, smaf.Event{Type: smaf.EventNoteOn, Channel: 0, Note: 60, Velocity: 80})
	collector.ResumeVoiceNote(3, smaf.Event{Type: smaf.EventNoteOn, Channel: 2, Note: 64, Velocity: 70, Program: 7, Value: 52}, 1500*time.Millisecond)
	collector.AudioEvent(3, smaf.Event{Type: smaf.EventVoice, Program: 8, SysEx: []byte{1, 0, 0, 1}})
	events, _ := collector.takeBatch()
	var definitions audioDefinitions
	operations := readAudio(t, definitions.encode(events))
	var ops []byte
	for _, operation := range operations {
		ops = append(ops, operation.op)
	}
	want := []byte{audioOpSelectSound, audioOpDefine, audioOpVoice, audioOpVoiceNoteOn, audioOpNoteOn, audioOpVoiceResume, audioOpVoice}
	if !bytes.Equal(ops, want) {
		t.Fatalf("operations % x, want % x", ops, want)
	}
	if !bytes.Equal(operations[1].data, []byte{1, 0, 0, 1}) || operations[2].operands[0] != 7 || operations[2].id != operations[1].id {
		t.Fatalf("definition %+v and voice %+v", operations[1], operations[2])
	}
	if !bytes.Equal(operations[3].operands, []byte{9, 36, 90, 7, 39}) {
		t.Fatalf("voice note operands % x", operations[3].operands)
	}
	if got := operations[5].operands; !bytes.Equal(got[:3], []byte{2, 64, 70}) || binary.BigEndian.Uint32(got[3:7]) != 1500 || got[7] != 7 || got[8] != 52 {
		t.Fatalf("voice resume operands % x", got)
	}
	// The same bytes in another slot are named by the definition already held.
	if operations[6].operands[0] != 8 || operations[6].id != operations[1].id {
		t.Fatalf("second voice %+v", operations[6])
	}
}

func TestPagesWithoutVoicesHearTheSameNotes(t *testing.T) {
	events := withoutVoices([]audioEvent{
		{Kind: audioVoice, Voice: 1, raw: []byte{1}},
		{Kind: audioNoteOn, Channel: 9, Note: 36, Velocity: 90, Voice: 1, Pitch: 39},
		{Kind: audioNoteResume, Channel: 0, Note: 60, Velocity: 80, Voice: 1, Pitch: 48, Age: 5},
	})
	if len(events) != 2 || events[0].Kind != audioNoteOn || events[0].Note != 36 || events[0].Voice != 0 || events[0].Pitch != 0 ||
		events[1].Kind != audioNoteResume || events[1].Voice != 0 || events[1].Pitch != 0 || events[1].Age != 5 {
		t.Fatalf("events = %+v", events)
	}
	var definitions audioDefinitions
	for _, operation := range readAudio(t, definitions.encode(events)) {
		if operation.op == audioOpVoice || operation.op == audioOpVoiceNoteOn || operation.op == audioOpVoiceResume {
			t.Fatalf("a page without voices received % x", operation.op)
		}
	}
}

func TestVoiceStreamOmitsRawSetupAndReusesCompressedDefinitions(t *testing.T) {
	raw := []byte{0xf0, 0x43, 0x79, 6, 0x7f, 3, 1, 0, 0, 1, 2, 3, 0xf7}
	patch := []byte{2, 0x1f, 0x40, 1, 8, 0xf0, 0xf0, 4, 0, 0, 6, 0, 6, 1, 2, 3}
	c := &audioCollector{voiceSlots: true}
	c.AudioEvent(1, smaf.Event{Type: smaf.EventSysEx, SysEx: raw})
	c.AudioEvent(1, smaf.Event{Type: smaf.EventVoice, Program: 2, SysEx: patch})
	c.AudioEvent(1, smaf.Event{Type: smaf.EventNoteOn, Channel: 9, Note: 45, Velocity: 64, Program: 2, Value: 18})
	events, _ := c.takeBatch()
	var defs audioDefinitions
	first := readAudio(t, defs.encode(events))
	again := readAudio(t, defs.encode(events))
	if len(first) != 4 || first[1].op != audioOpDefine || !bytes.Equal(first[1].data, patch) ||
		len(again) != 3 || again[1].op != audioOpVoice || again[1].id != first[1].id || again[2].op != audioOpVoiceNoteOn {
		t.Fatalf("initial %+v, repeated %+v", first, again)
	}
	c.MIDISysEx([]byte{0xf0, 0x43, 0x79, 6, 0x7f, 0x7f, 0xf7})
	c.voiceSlots = false
	c.MIDISysEx(raw)
	events, _ = c.takeBatch()
	if len(events) != 2 || !bytes.Equal(events[1].raw, raw) {
		t.Fatalf("device and legacy messages = %+v", events)
	}
}

func TestCompactVoicePreservesDifferentPitchesAndPlainNotes(t *testing.T) {
	events := []audioEvent{
		{Kind: audioNoteOn, Channel: 15, Note: 70, Velocity: 100, Voice: 255, Pitch: 70},
		{Kind: audioNoteOn, Channel: 9, Note: 45, Velocity: 42, Voice: 1, Pitch: 18},
		{Kind: audioNoteOn, Note: 60, Velocity: 30},
	}
	compact := audioDefinitions{compactVoice: true}
	ordinary := audioDefinitions{}
	want := []byte{0x2f, 70, 100, 255, 0x18, 9, 45, 42, 1, 18, 1, 0, 60, 30}
	if got := compact.encode(events)[4:]; !bytes.Equal(got, want) {
		t.Fatalf("compact notes %x", got)
	}
	if got := ordinary.encode(events)[4:]; !bytes.Equal(got, append([]byte{0x18, 15, 70, 100, 255, 70}, want[4:]...)) {
		t.Fatalf("unnegotiated notes %x", got)
	}
}

func TestDrumKeyFallbackCoversOnOffAndResume(t *testing.T) {
	c := &audioCollector{voiceSlots: true}
	hit := smaf.Event{Type: smaf.EventNoteOn, Channel: 9, Note: 31, MIDINote: 47, Velocity: 90, Program: 1, Value: 31}
	c.AudioEvent(3, hit)
	c.ResumeVoiceNote(3, hit, 20*time.Millisecond)
	c.AudioEvent(3, smaf.Event{Type: smaf.EventNoteOff, Channel: 9, Note: 31, MIDINote: 47})
	events, _ := c.takeBatch()
	for _, voiced := range []bool{true, false} {
		want := byte(31)
		if !voiced {
			want = 47
			events = withoutVoices(events)
		}
		var definitions audioDefinitions
		operations := readAudio(t, definitions.encode(events))
		if len(operations) != 4 {
			t.Fatalf("stream operations %+v", operations)
		}
		for _, op := range operations[1:] {
			if op.operands[0] != 9 || op.operands[1] != want {
				t.Fatalf("voiced %t, operation %+v, want key %d", voiced, op, want)
			}
		}
	}
}

func TestROMDrumRegistersSurviveVoiceStream(t *testing.T) {
	patch := []byte{4, 0x2e, 0xe0, 0, 8, 0xf0, 0xf0, 16, 0, 0}
	collector := &audioCollector{voiceSlots: true}
	collector.AudioEvent(3, smaf.Event{Type: smaf.EventVoice, Program: 7, SysEx: patch})
	collector.AudioEvent(3, smaf.Event{Type: smaf.EventNoteOn, Channel: 9, Note: 36, Velocity: 100, Program: 7, Value: 36})
	events, _ := collector.takeBatch()
	var definitions audioDefinitions
	stream := readAudio(t, definitions.encode(events))
	if len(stream) != 4 || stream[1].op != audioOpDefine || !bytes.Equal(stream[1].data, patch) ||
		stream[2].op != audioOpVoice || stream[2].id != stream[1].id || stream[2].operands[0] != 7 ||
		stream[3].op != audioOpVoiceNoteOn || !bytes.Equal(stream[3].operands, []byte{9, 36, 100, 7, 36}) {
		t.Fatalf("drum stream = %+v", stream)
	}
	plain := withoutVoices(events)
	if len(plain) != 1 || plain[0].Kind != audioNoteOn || plain[0].Note != 36 || plain[0].Voice != 0 {
		t.Fatalf("plain drum fallback = %+v", plain)
	}
}
