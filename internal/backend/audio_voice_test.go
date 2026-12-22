package backend

import (
	"bytes"
	"slices"
	"testing"
	"time"

	"github.com/movingwoo/wfeature/internal/audio/smaf"
)

// voiceResumeProbe records what an FM-capable page receives, in order.
type voiceResumeProbe struct {
	ownedAudioProbe
	resumed []AudioVoiceState
}

func (sink *voiceResumeProbe) ResumeNote(sound AudioHandle, channel, note, velocity uint8, age time.Duration) {
	sink.resumed = append(sink.resumed, AudioVoiceState{Sound: sound, Channel: channel, Note: note, Velocity: velocity, Age: age})
	sink.events = append(sink.events, ownedAudioEvent{sound, smaf.Event{Type: smaf.EventNoteOn, Channel: channel, Note: note, Velocity: velocity}})
}

func (sink *voiceResumeProbe) ResumeVoiceNote(sound AudioHandle, event smaf.Event, age time.Duration) {
	sink.resumed = append(sink.resumed, AudioVoiceState{Sound: sound, Channel: event.Channel, Note: event.Note, MIDINote: event.MIDINote, Velocity: event.Velocity, Age: age, Voice: event.Program, Pitch: event.Value})
	sink.events = append(sink.events, ownedAudioEvent{sound, event})
}

func testVoiceBytes() []byte {
	voice := smaf.Voice{BasicOctave: 1}
	voice.Operators[0] = smaf.Operator{Multiple: 2, TotalLevel: 20, Attack: 15, Decay: 4, Release: 6, Feedback: 3}
	voice.Operators[1] = smaf.Operator{Multiple: 1, Attack: 15, Decay: 2, SustainLevel: 3, Release: 7}
	return voice.Encode()
}

func voicedScore() []smaf.Event {
	return []smaf.Event{
		{Type: smaf.EventVoice, Program: 1, SysEx: testVoiceBytes()},
		{Type: smaf.EventProgramChange, Channel: 2, Program: 11},
		{Type: smaf.EventNoteOn, Channel: 2, Note: 60, Velocity: 100, Program: 1, Value: 48},
		{Time: 500, Type: smaf.EventNoteOff, Channel: 2, Note: 60},
		{Time: 1000, Type: smaf.EventEnd},
	}
}

func TestAudioVoicesReachOwnedSinksAndLegacySinksHearOrdinaryNotes(t *testing.T) {
	owned := &ownedAudioProbe{}
	audio := NewAudio(owned)
	handle := loadOwnedAudio(t, audio, voicedScore())
	audio.Advance(0)
	definitions := owned.ofType(smaf.EventVoice)
	if len(definitions) != 1 || definitions[0].sound != handle || definitions[0].event.Program != 1 || !bytes.Equal(definitions[0].event.SysEx, testVoiceBytes()) {
		t.Fatalf("definitions = %+v", definitions)
	}
	notes := owned.ofType(smaf.EventNoteOn)
	if len(notes) != 1 || notes[0].event.Program != 1 || notes[0].event.Value != 48 || notes[0].event.Note != 60 {
		t.Fatalf("notes = %+v", notes)
	}
	if len(owned.calls) != 0 {
		t.Fatalf("an owned sink received legacy calls %v", owned.calls)
	}

	legacy := &recordingSink{}
	audio = NewAudio(legacy)
	loadOwnedAudio(t, audio, voicedScore())
	audio.Advance(0)
	if !slices.Contains(legacy.calls, "on 2 60 100") || legacy.count("sysex") != 0 {
		t.Fatalf("legacy calls = %v", legacy.calls)
	}
}

func TestAudioVoiceReconstructionDefinesBeforeNotes(t *testing.T) {
	for _, mode := range []string{"reconnect", "encoded checkpoint"} {
		t.Run(mode, func(t *testing.T) {
			now := time.Unix(1000, 0)
			clock := func() time.Time { return now }
			first := &voiceResumeProbe{}
			audio := NewAudioWithClock(first, clock)
			handle := loadOwnedAudio(t, audio, voicedScore())
			audio.Advance(0)
			now = now.Add(100 * time.Millisecond)
			audio.Advance(100 * time.Millisecond)
			sink := first
			if mode == "encoded checkpoint" {
				saved := captureOwnedAudio(t, audio)
				if len(saved.Output.Notes) != 1 || saved.Output.Notes[0].Voice != 1 || saved.Output.Notes[0].Pitch != 48 {
					t.Fatalf("captured notes = %+v", saved.Output.Notes)
				}
				encoded, err := EncodeCheckpointRecord(saved)
				if err != nil {
					t.Fatal(err)
				}
				var decoded AudioState
				if err := DecodeCheckpointRecord(encoded, &decoded); err != nil {
					t.Fatal(err)
				}
				sink = &voiceResumeProbe{}
				audio, err = NewAudioFromStateWithClock(decoded, sink, clock)
				if err != nil {
					t.Fatal(err)
				}
				audio.ActivateOutputClock()
			}
			sink.events, sink.resumed = nil, nil
			audio.ResumeOutput()
			definition := slices.IndexFunc(sink.events, func(event ownedAudioEvent) bool { return event.event.Type == smaf.EventVoice })
			note := slices.IndexFunc(sink.events, func(event ownedAudioEvent) bool { return event.event.Type == smaf.EventNoteOn })
			if definition < 0 || note < 0 || definition > note || sink.events[definition].sound != handle {
				t.Fatalf("reconstruction order = %+v", sink.events)
			}
			if len(sink.resumed) != 1 || sink.resumed[0].Voice != 1 || sink.resumed[0].Pitch != 48 || sink.resumed[0].Age != 100*time.Millisecond {
				t.Fatalf("resumed = %+v", sink.resumed)
			}
		})
	}
}

func TestAudioVoiceRestartDefinesAgainAndStopForgets(t *testing.T) {
	sink := &voiceResumeProbe{}
	audio := NewAudio(sink)
	handle := loadOwnedAudio(t, audio, voicedScore())
	audio.Advance(0)
	audio.Stop(handle)
	sink.events = nil
	audio.ResumeOutput()
	if len(sink.ofType(smaf.EventVoice)) != 0 {
		t.Fatal("a stopped sound's voices were defined again")
	}
	if err := audio.Play(handle, 0, false); err != nil {
		t.Fatal(err)
	}
	audio.Advance(0)
	if len(sink.ofType(smaf.EventVoice)) != 1 {
		t.Fatalf("a restarted sound did not define its voice: %+v", sink.events)
	}
}

func TestAudioVoiceEventsAreValidated(t *testing.T) {
	for name, events := range map[string][]smaf.Event{
		"undecodable voice":     {{Type: smaf.EventVoice, Program: 1, SysEx: []byte{1, 0, 0}}, {Time: 1, Type: smaf.EventEnd}},
		"voice without slot":    {{Type: smaf.EventVoice, SysEx: testVoiceBytes()}, {Time: 1, Type: smaf.EventEnd}},
		"pitch without slot":    {{Type: smaf.EventNoteOn, Note: 60, Velocity: 1, Value: 60}, {Time: 1, Type: smaf.EventEnd}},
		"pitch past MIDI":       {{Type: smaf.EventNoteOn, Note: 60, Velocity: 1, Program: 1, Value: 128}, {Time: 1, Type: smaf.EventEnd}},
		"melodic substitute":    {{Type: smaf.EventNoteOff, Note: 31, MIDINote: 47}},
		"wrong drum key":        {{Type: smaf.EventNoteOff, Channel: 9, Note: 31, MIDINote: 48}},
		"plain drum substitute": {{Type: smaf.EventNoteOn, Channel: 9, Note: 31, MIDINote: 47, Velocity: 100}},
		"unknown event type":    {{Type: smaf.EventVoice + 1}, {Time: 1, Type: smaf.EventEnd}},
	} {
		if _, err := NewAudio(nil).LoadEvents(events); err == nil {
			t.Errorf("%s was loaded", name)
		}
	}
}

func TestAudioModulationIsReplayedAndReset(t *testing.T) {
	sink := &voiceResumeProbe{}
	audio := NewAudio(sink)
	handle := loadOwnedAudio(t, audio, []smaf.Event{
		{Type: smaf.EventControlChange, Channel: 2, Control: 1, Value: 100},
		{Type: smaf.EventNoteOn, Channel: 2, Note: 60, Velocity: 100},
		{Time: 10, Type: smaf.EventControlChange, Channel: 3, Control: 1, Value: 40},
		{Time: 10, Type: smaf.EventControlChange, Channel: 3, Control: 121},
		{Time: 1000, Type: smaf.EventEnd},
	})
	audio.Advance(10 * time.Millisecond)
	saved := captureOwnedAudio(t, audio)
	owned := saved.Output.Sounds[0]
	if owned.Sound != handle || owned.Channels[2].Modulation != 100 || owned.Channels[3].Modulation != 0 {
		t.Fatalf("modulation state = %d, %d", owned.Channels[2].Modulation, owned.Channels[3].Modulation)
	}
	sink.events = nil
	audio.ResumeOutput()
	modulation := slices.IndexFunc(sink.events, func(event ownedAudioEvent) bool {
		return event.event.Type == smaf.EventControlChange && event.event.Channel == 2 && event.event.Control == 1 && event.event.Value == 100
	})
	note := slices.IndexFunc(sink.events, func(event ownedAudioEvent) bool { return event.event.Type == smaf.EventNoteOn })
	if modulation < 0 || note < 0 || modulation > note {
		t.Fatalf("reconstruction lost the channel's modulation: %+v", sink.events)
	}
}

func TestAudioStateBeforeVoicesRefusesVoiceEvents(t *testing.T) {
	for name, event := range map[string]smaf.Event{
		"definition":  {Type: smaf.EventVoice, Program: 1, SysEx: testVoiceBytes()},
		"voiced note": {Type: smaf.EventNoteOn, Note: 60, Velocity: 1, Program: 1, Value: 48},
	} {
		state := checkpointAudioVersionFixture(9)
		state.Sounds[0].Events = append([]smaf.Event{event}, state.Sounds[0].Events...)
		if err := validateAudioState(state); err == nil {
			t.Errorf("a version 9 state with a %s was accepted", name)
		}
		state.Version = 10
		state.Output.Notes[0].Voice, state.Output.Notes[0].Pitch = 1, 48
		if err := validateAudioState(state); err != nil {
			t.Errorf("a version 10 state with a %s was refused: %v", name, err)
		}
	}
}

// A sound is silenced when it ends or stops, so no path in this package
// leaves a finished owner with sounding notes today. A record that has one
// still gets the voices its retained notes name.
func TestAudioRestoreDefinesVoicesForAStoppedOwnersSoundingNote(t *testing.T) {
	now := time.Unix(1000, 0)
	clock := func() time.Time { return now }
	audio := NewAudioWithClock(&voiceResumeProbe{}, clock)
	handle := loadOwnedAudio(t, audio, []smaf.Event{
		{Type: smaf.EventVoice, Program: 1, SysEx: testVoiceBytes()},
		{Type: smaf.EventNoteOn, Channel: 9, Note: 36, Velocity: 100, Program: 1, Value: 39},
		{Time: 1000, Type: smaf.EventEnd},
	})
	now = now.Add(50 * time.Millisecond)
	audio.Advance(50 * time.Millisecond)
	saved := captureOwnedAudio(t, audio)
	if len(saved.Output.Notes) != 1 || saved.Output.Notes[0].Voice != 1 {
		t.Fatalf("the drum note is not retained: %+v", saved.Output.Notes)
	}
	saved.Sounds[0].Playing, saved.Sounds[0].ActiveNotes, saved.Sounds[0].Cursor = false, nil, 0
	sink := &voiceResumeProbe{}
	restored, err := NewAudioFromStateWithClock(saved, sink, clock)
	if err != nil {
		t.Fatal(err)
	}
	restored.ActivateOutputClock()
	restored.ResumeOutput()
	definition := slices.IndexFunc(sink.events, func(event ownedAudioEvent) bool { return event.event.Type == smaf.EventVoice && event.sound == handle })
	if definition < 0 || len(sink.resumed) != 1 || sink.resumed[0].Voice != 1 {
		t.Fatalf("the sounding drum's voice was not defined again: events %+v, resumed %+v", sink.events, sink.resumed)
	}
}

func TestSampledVoiceSurvivesCheckpointAsCompressedDefinitionBeforeNote(t *testing.T) {
	data := []byte{2, 0x1f, 0x40, 1, 8, 0xf0, 0xf0, 4, 0, 0, 6, 0, 6, 1, 2, 3}
	now := time.Unix(100, 0)
	clock := func() time.Time { return now }
	audio := NewAudioWithClock(&voiceResumeProbe{}, clock)
	events := voicedScore()
	events[0].SysEx = data
	handle := loadOwnedAudio(t, audio, events)
	audio.Advance(0)
	saved := captureOwnedAudio(t, audio)
	sink := &voiceResumeProbe{}
	restored, err := NewAudioFromStateWithClock(saved, sink, clock)
	if err != nil {
		t.Fatal(err)
	}
	restored.ResumeOutput()
	def := slices.IndexFunc(sink.events, func(e ownedAudioEvent) bool { return e.event.Type == smaf.EventVoice })
	on := slices.IndexFunc(sink.events, func(e ownedAudioEvent) bool { return e.event.Type == smaf.EventNoteOn })
	if def < 0 || on <= def || sink.events[def].sound != handle || !bytes.Equal(sink.events[def].event.SysEx, data) ||
		len(sink.resumed) != 1 || sink.resumed[0].Voice != 1 {
		t.Fatalf("restored voices = %+v", sink.events)
	}
	saved.Sounds[0].Events[0].SysEx[12] = 7
	if _, err := NewAudioFromState(saved, nil); err == nil {
		t.Fatal("restored an out-of-bounds sample end")
	}
}

func TestSampledVoiceBudgetIncludesSharedWaveReferences(t *testing.T) {
	patch := append([]byte{2, 0x1f, 0x40, 1, 8, 0xf0, 0xf0, 4, 0, 0, 6, 0, 6}, make([]byte, 8192)...)
	events := []smaf.Event{{Type: smaf.EventVoice, Program: 1, SysEx: patch}, {Type: smaf.EventVoice, Program: 2, SysEx: patch}, {Time: 1, Type: smaf.EventEnd}}
	if _, err := NewAudio(nil).LoadEvents(events[1:]); err != nil {
		t.Fatal(err)
	}
	if _, err := NewAudio(nil).LoadEvents(events); err == nil {
		t.Fatal("accepted too many sampled voice bytes")
	}
}

func TestDrumGateAcrossReconstruction(t *testing.T) {
	// 200 ms at 8 kHz. Release rate 15 ends well before reconstruction.
	sample := func(flags byte) []byte {
		return append([]byte{2, 31, 64, 0, flags, 0xf0, 0xf0, 0, 0, 6, 64, 6, 64}, make([]byte, 800)...)
	}
	for _, test := range []struct {
		name   string
		data   []byte
		resume bool
	}{
		{"sample", sample(0), false},
		{"sample XOF", sample(8), true},
		{"selector", []byte{3, 0}, false},
		{"selector XOF", []byte{3, 8}, true},
		{"ROM", []byte{4, 46, 224, 0, 0, 0xf0, 0xf0, 16, 0, 0}, false},
		{"ROM XOF", []byte{4, 46, 224, 0, 8, 0xf0, 0xf0, 16, 0, 0}, true},
		{"kit", nil, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			now := time.Unix(10, 0)
			clock := func() time.Time { return now }
			sink := &voiceResumeProbe{}
			audio := NewAudioWithClock(sink, clock)
			events := []smaf.Event{
				{Type: smaf.EventNoteOn, Channel: 9, Note: 17, Velocity: 127},
				{Time: 20, Type: smaf.EventNoteOff, Channel: 9, Note: 17},
				{Time: 500, Type: smaf.EventEnd},
			}
			if test.data != nil {
				events[0].Program, events[0].Value = 1, 17
				events = append([]smaf.Event{{Type: smaf.EventVoice, Program: 1, SysEx: test.data}}, events...)
			}
			loadOwnedAudio(t, audio, events)
			audio.Advance(0)
			now = now.Add(100 * time.Millisecond)
			audio.Advance(100 * time.Millisecond)
			if len(sink.ofType(smaf.EventNoteOff)) != 1 {
				t.Fatal("missing live note-off")
			}
			saved := captureOwnedAudio(t, audio)
			restored := &voiceResumeProbe{}
			replay, err := NewAudioFromStateWithClock(saved, restored, clock)
			if err != nil {
				t.Fatal(err)
			}
			replay.ActivateOutputClock()
			audio.ResumeOutput()
			replay.ResumeOutput()
			for name, probe := range map[string]*voiceResumeProbe{"reconnect": sink, "restore": restored} {
				if !test.resume && len(probe.resumed) != 0 {
					t.Errorf("%s replayed a released drum", name)
				}
				if test.resume && (len(probe.resumed) != 1 || probe.resumed[0].Age != 100*time.Millisecond) {
					t.Errorf("%s lost the ringing drum: %+v", name, probe.resumed)
				}
			}
		})
	}
}

func TestRemappedDrumsStaySeparateUntilMIDIFallback(t *testing.T) {
	events := []smaf.Event{
		{Type: smaf.EventVoice, Program: 1, SysEx: []byte{3, 0}},
		{Type: smaf.EventVoice, Program: 2, SysEx: []byte{3, 2}},
		{Type: smaf.EventNoteOn, Channel: 9, Note: 31, MIDINote: 47, Velocity: 100, Program: 1, Value: 31},
		{Type: smaf.EventNoteOn, Channel: 9, Note: 47, Velocity: 100, Program: 2, Value: 47},
		{Time: 40, Type: smaf.EventNoteOff, Channel: 9, Note: 31, MIDINote: 47},
		{Time: 90, Type: smaf.EventNoteOff, Channel: 9, Note: 47},
		{Time: 500, Type: smaf.EventEnd},
	}
	now := time.Unix(10, 0)
	clock := func() time.Time { return now }
	sink := &voiceResumeProbe{}
	audio := NewAudioWithClock(sink, clock)
	loadOwnedAudio(t, audio, events)
	audio.Advance(0)
	saved := captureOwnedAudio(t, audio)
	if len(saved.Sounds[0].ActiveNotes) != 2 || len(saved.Output.Notes) != 2 {
		t.Fatalf("merged hits: %+v", saved.Output.Notes)
	}
	data, err := EncodeCheckpointRecord(saved)
	if err != nil {
		t.Fatal(err)
	}
	var decoded AudioState
	if err := DecodeCheckpointRecord(data, &decoded); err != nil {
		t.Fatal(err)
	}
	audio, err = NewAudioFromStateWithClock(decoded, sink, clock)
	if err != nil {
		t.Fatal(err)
	}
	audio.ActivateOutputClock()
	audio.ResumeOutput()
	if len(sink.resumed) != 2 || sink.resumed[0].Note != 31 || sink.resumed[0].MIDINote != 47 || sink.resumed[1].Note != 47 {
		t.Fatalf("resumed %+v", sink.resumed)
	}
	now = now.Add(40 * time.Millisecond)
	audio.Advance(40 * time.Millisecond)
	after := captureOwnedAudio(t, audio)
	if len(after.Output.Notes) != 1 || after.Output.Notes[0].Note != 47 || len(after.Sounds[0].ActiveNotes) != 1 {
		t.Fatalf("wrong hit released: %+v", after.Output.Notes)
	}
	decoded.Output.Notes[0].MIDINote = 48
	if _, err := NewAudioFromStateWithClock(decoded, sink, clock); err == nil {
		t.Fatal("accepted an unrelated kit key on restored output")
	}
	legacy := &recordingSink{}
	plain := NewAudio(legacy)
	loadOwnedAudio(t, plain, events)
	plain.Advance(0)
	plain.Advance(40 * time.Millisecond)
	if legacy.count("on 9 47 100") != 2 || legacy.count("off 9 47 0") != 1 {
		t.Fatalf("ordinary MIDI calls %v", legacy.calls)
	}
}

func TestSampleLoopSustainAcrossReconstruction(t *testing.T) {
	patch := func(flags byte) []byte {
		return []byte{2, 0x1f, 0x40, 0, flags, 0xf0, 0xf0, 0, 0, 0, 0, 0, 6, 1, 2, 3}
	}
	for _, name := range []string{"note off", "all notes off"} {
		t.Run(name, func(t *testing.T) {
			now := time.Unix(10, 0)
			clock := func() time.Time { return now }
			audio := NewAudioWithClock(&voiceResumeProbe{}, clock)
			events := []smaf.Event{
				{Type: smaf.EventVoice, Program: 1, SysEx: patch(0)},
				{Type: smaf.EventVoice, Program: 2, SysEx: patch(2)},
				{Type: smaf.EventControlChange, Control: 64, Value: 127},
				{Type: smaf.EventNoteOn, Note: 60, Program: 1, Value: 60, Velocity: 100},
				{Type: smaf.EventNoteOn, Note: 62, Program: 2, Value: 62, Velocity: 100},
			}
			if name == "note off" {
				events = append(events, smaf.Event{Time: 20, Type: smaf.EventNoteOff, Note: 60}, smaf.Event{Time: 20, Type: smaf.EventNoteOff, Note: 62})
			} else {
				events = append(events, smaf.Event{Time: 20, Type: smaf.EventControlChange, Control: 123})
			}
			loadOwnedAudio(t, audio, append(events, smaf.Event{Time: 200, Type: smaf.EventControlChange, Control: 64}, smaf.Event{Time: 500, Type: smaf.EventEnd}))
			audio.Advance(0)
			now = now.Add(100 * time.Millisecond)
			audio.Advance(100 * time.Millisecond)
			saved := captureOwnedAudio(t, audio)
			if notes := saved.Output.Notes; len(notes) != 1 || notes[0].Voice != 2 || !notes[0].Released {
				t.Fatalf("pedal held the wrong notes: %+v", notes)
			}
			sink := &voiceResumeProbe{}
			restored, err := NewAudioFromStateWithClock(saved, sink, clock)
			if err != nil {
				t.Fatal(err)
			}
			restored.ActivateOutputClock()
			restored.ResumeOutput()
			if len(sink.resumed) != 1 || sink.resumed[0].Voice != 2 || sink.resumed[0].Age != 100*time.Millisecond {
				t.Fatalf("restored the wrong notes: %+v", sink.resumed)
			}
			now = now.Add(100 * time.Millisecond)
			restored.Advance(200 * time.Millisecond)
			if notes := captureOwnedAudio(t, restored).Output.Notes; len(notes) != 0 {
				t.Fatalf("pedal up kept notes: %+v", notes)
			}
		})
	}
}
