package skt

import (
	"testing"
	"time"

	"github.com/movingwoo/wfeature/internal/jvm"
)

func TestMMPPMediaPlaybackAndVibration(t *testing.T) {
	archive, err := Open(canvasJAR)
	if err != nil {
		t.Fatal(err)
	}
	archive.Descriptor.EZJava = true
	guest, err := Start(archive, testRuntimeOptions(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = guest.Destroy(true) })
	sink := newMediaPauseProbe()
	clock := installMediaPauseClock(guest, sink)
	player, err := guest.VM.NewObject("mmpp/media/MediaPlayer", "()V")
	if err != nil {
		t.Fatal(err)
	}
	sound := jvm.ReferenceValue(jvm.NewByteArray(audioStopSound()))
	call := func(name, descriptor string, args ...jvm.Value) {
		t.Helper()
		wipiStreamCall(t, guest, player, name, descriptor, args...)
	}
	check := func(volume int, looping bool) {
		t.Helper()
		state, err := guest.audioTimeline().CaptureState()
		if err != nil || len(state.Sounds) != 1 {
			t.Fatalf("sounds=%d, err=%v", len(state.Sounds), err)
		}
		sound := state.Sounds[0]
		if !sound.Playing || sound.Repeat != looping || sound.Volume != volume || len(sound.Events) == 0 {
			t.Fatalf("playing=%v, repeating=%v, volume=%d, events=%d", sound.Playing, sound.Repeat, sound.Volume, len(sound.Events))
		}
	}
	call("stop", "()V")
	call("setMediaSource", "([B)V", sound)
	call("setPlayBackLoop", "(Z)V", jvm.IntValue(1))
	call("setVolumeLevel", "(Ljava/lang/String;)V", jvm.ReferenceValue(guest.VM.NewString("3")))
	call("start", "()V")
	check(60, true)
	call("setVolumeLevel", "(Ljava/lang/String;)V", jvm.ReferenceValue(guest.VM.NewString("1")))
	check(20, true)
	call("setMediaSource", "([B)V", sound)
	call("setPlayBackLoop", "(Z)V", jvm.IntValue(0))
	for i := 0; i < 3; i++ {
		call("start", "()V")
		check(20, false)
		call("stop", "()V")
		if state, err := guest.audioTimeline().CaptureState(); err != nil || len(state.Sounds) != 0 {
			t.Fatalf("stopped sounds=%d, err=%v", len(state.Sounds), err)
		}
	}
	call("start", "()V")
	guest.AdvanceAudio()
	clock.advance(time.Second)
	guest.AdvanceAudio()
	state, err := guest.audioTimeline().CaptureState()
	if err != nil || len(state.Sounds) != 1 {
		t.Fatalf("completed sounds=%d, err=%v", len(state.Sounds), err)
	}
	completed := state.Sounds[0]
	if completed.Playing || completed.Completed != 1 || sink.on[completed.Handle] != 1 || sink.off[completed.Handle] != 1 {
		t.Fatalf("completed playing=%t, passes=%d, attacks=%d, releases=%d", completed.Playing,
			completed.Completed, sink.on[completed.Handle], sink.off[completed.Handle])
	}
	call("setPlayBackLoop", "(Z)V", jvm.IntValue(1))
	call("start", "()V")
	check(20, true)
	if _, err := guest.VM.InvokeStatic("mmpp/media/Vibration", "start", "(II)V", jvm.IntValue(100), jvm.IntValue(1000)); err != nil {
		t.Fatal(err)
	}
	if vibration := guest.Vibration(); vibration.Level != 100 || vibration.Duration != time.Second {
		t.Fatalf("vibration=%+v", vibration)
	}
}
