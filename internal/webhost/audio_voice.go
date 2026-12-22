package webhost

import (
	"time"

	"github.com/movingwoo/wfeature/internal/audio/smaf"
	"github.com/movingwoo/wfeature/internal/backend"
)

// negotiatedStreamFeature reports whether the page asked for a sound feature
// only the binary stream carries: a sound's own FM voices (voice=1), whose
// definitions travel once each by id, and the velocity that sets a stream
// wave's level (wavevelocity=1). A page that did not ask hears the same notes
// on its ordinary instruments and every wave at full level.
func negotiatedStreamFeature(value string, ownership bool, protocol int) bool {
	return value == "1" && ownership && protocol == protocolStream
}

// ResumeVoiceNote is ResumeNote for a held note that plays its sound's own
// voice. sendAudio removes the voice for pages that did not request it.
func (a *audioCollector) ResumeVoiceNote(sound backend.AudioHandle, event smaf.Event, age time.Duration) {
	a.append(audioEvent{Kind: audioNoteResume, Sound: uint32(sound), Channel: event.Channel, Note: event.Note, midiNote: event.MIDINote,
		Velocity: event.Velocity, Age: audioAgeMilliseconds(age), Voice: event.Program, Pitch: event.Value})
}

// withoutVoices keeps every note of a batch for a page without FM voices and
// drops what only such a page reads.
func withoutVoices(events []audioEvent) []audioEvent {
	plain := events[:0]
	for _, event := range events {
		if event.Kind == audioVoice {
			continue
		}
		if event.midiNote != 0 {
			event.Note = event.midiNote
		}
		event.Voice, event.Pitch = 0, 0
		plain = append(plain, event)
	}
	return plain
}
