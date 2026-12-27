package backend

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCheckpointPreviewMatchesActiveSlot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "owner")
	store := NewDirectorySaveStore(root)
	id := SaveIdentity([]byte("archive"))
	encode := func(compact bool, value string) []byte {
		t.Helper()
		data, err := EncodeCheckpoint(Checkpoint{Variant: CheckpointSKTClet, Identity: id, CompactCletHeap: compact, Runtime: []byte(value)})
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	paths, err := replacementPaths(root)
	if err != nil {
		t.Fatal(err)
	}
	preview := func(slot string, want string) {
		t.Helper()
		info, err := os.Stat(filepath.Join(paths.directory, slot))
		if err != nil {
			t.Fatal(err)
		}
		got, found, err := NewDirectorySaveStore(root).CheckpointPreview(id)
		if err != nil || !found || !got.SavedAt.Equal(info.ModTime()) || string(got.Image) != want {
			t.Fatalf("preview = %+v, %v, %v, want %q at %v", got, found, err, want, info.ModTime())
		}
	}
	if _, found, err := store.CheckpointPreview(id); err != nil || found {
		t.Fatalf("missing slot preview = %v, %v", found, err)
	}
	initial, compact, later := encode(false, "initial"), encode(true, "compact"), encode(false, "later")
	if err := store.StoreCheckpoint(id, initial); err != nil {
		t.Fatal(err)
	}
	preview(checkpointSlotName(id), "")
	if err := store.StoreCheckpointWithPreview(id, compact, []byte("picture")); err != nil {
		t.Fatal(err)
	}
	preview(compactCletSlotName(id), "picture")
	if err := store.StoreCheckpointWithPreview(id, []byte("invalid"), []byte("wrong")); err == nil {
		t.Fatal("damaged checkpoint was accepted")
	}
	preview(compactCletSlotName(id), "picture")
	saved, _, _ := store.CheckpointPreview(id)
	slot := filepath.Join(paths.directory, compactCletSlotName(id))
	if err := os.Chtimes(slot, saved.SavedAt.Add(time.Hour), saved.SavedAt.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if copied, found, err := store.CheckpointPreview(id); err != nil || !found || !copied.SavedAt.Equal(saved.SavedAt) {
		t.Fatalf("a new file time replaced the original save time: %+v, %v", copied, err)
	}
	// An older build replaced its own slot while the compact file survived.
	if err := writeSaveFile(filepath.Join(paths.directory, checkpointSlotName(id)), later); err != nil {
		t.Fatal(err)
	}
	preview(checkpointSlotName(id), "")
	if err := store.StoreCheckpointWithPreview(id, initial, []byte("new")); err != nil {
		t.Fatal(err)
	}
	preview(checkpointSlotName(id), "new")
	if err := store.StoreCheckpoint(id, later); err != nil {
		t.Fatal(err)
	}
	preview(checkpointSlotName(id), "")
	if entries, err := store.SnapshotSaves(); err != nil || len(entries) != 0 {
		t.Fatalf("preview leaked into ordinary saves: %+v, %v", entries, err)
	}
	if err := store.StoreCheckpointWithPreview(id, initial, bytes.Repeat([]byte("x"), checkpointPreviewLimit+1)); err != nil {
		t.Fatal(err)
	}
	preview(checkpointSlotName(id), "")
	if data, found, err := store.LoadCheckpoint(id); err != nil || !found || !bytes.Equal(data, initial) {
		t.Fatal("oversized preview affected checkpoint")
	}
}

func TestCheckpointPreviewIgnoresUnusableSideFiles(t *testing.T) {
	root := filepath.Join(t.TempDir(), "owner")
	store := NewDirectorySaveStore(root)
	id := SaveIdentity([]byte("authored archive"))
	data, err := EncodeCheckpoint(Checkpoint{Identity: id, Variant: CheckpointKTFJava, Runtime: []byte("{}")})
	if err != nil {
		t.Fatal(err)
	}
	paths, err := replacementPaths(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.StoreCheckpointWithPreview(id, data, []byte("ok")); err != nil {
		t.Fatal(err)
	}
	side := filepath.Join(paths.directory, previewName(id))
	check := func() {
		t.Helper()
		preview, found, err := store.CheckpointPreview(id)
		if err != nil || !found || len(preview.Image) != 0 || preview.SavedAt.IsZero() {
			t.Fatalf("expected only the save time, found %v, bytes %d, error %v", found, len(preview.Image), err)
		}
	}
	if err := os.Truncate(side, previewHeaderSize+checkpointPreviewLimit+1); err != nil {
		t.Fatal(err)
	}
	check()
	if err := os.Truncate(side, previewHeaderSize-1); err != nil {
		t.Fatal(err)
	}
	check()
	if err := os.Remove(side); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(side, 0700); err != nil {
		t.Fatal(err)
	}
	if err := store.StoreCheckpointWithPreview(id, data, []byte("unused")); err != nil {
		t.Fatal(err)
	}
	check()
	if saved, found, err := store.LoadCheckpoint(id); err != nil || !found || !bytes.Equal(saved, data) {
		t.Fatal("an unavailable preview prevented a valid save")
	}
}
