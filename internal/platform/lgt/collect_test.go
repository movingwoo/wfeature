package lgt

import (
	"context"
	"testing"

	"github.com/movingwoo/wfeature/internal/armcore"
	"github.com/movingwoo/wfeature/internal/backend"
)

// The collector is the one piece here that can break a title by working: a
// live object it frees is memory the guest goes on reading, and the fault
// lands far from the release. So every test below is about what must *not* be
// reclaimed as much as what must.

// newCollectableObject builds an instance of a platform class nothing holds a
// reference to, and answers it with the block it was given.
func newCollectableObject(t *testing.T, client *Client, name string) uint32 {
	t.Helper()
	object, err := newTestObject(t, client, name)
	if err != nil {
		t.Fatalf("allocate %s: %v", name, err)
	}
	// Every allocation is pinned for the platform call that built it; these
	// tests are that call, and they are done building.
	client.releaseJavaPins(0)
	return object
}

func collect(t *testing.T, client *Client) CollectionStats {
	t.Helper()
	stats, err := client.collectJavaObjects(nil)
	if err != nil {
		t.Fatalf("collect: %v", err)
	}
	return stats
}

func tracked(client *Client, object uint32) bool {
	_, ok := client.javaRuntimeState().objects[object]
	return ok
}

// A cycle never frees what it has only just found unreachable. That grace is
// what makes the collector safe to run from inside a platform call, so it is
// pinned here rather than left as an implementation detail.
func TestJavaCollectorFreesOnlyAfterAGraceCycle(t *testing.T) {
	client := fixtureClient(t)
	object := newCollectableObject(t, client, "java/lang/Object")
	before := client.arena.used()

	first := collect(t, client)
	if first.Condemned == 0 {
		t.Fatal("an unreachable object was not condemned")
	}
	if first.Freed != 0 {
		t.Fatalf("an object was freed in the cycle that first found it unreachable: %d", first.Freed)
	}
	if !tracked(client, object) {
		t.Fatal("a condemned object stopped being tracked")
	}

	second := collect(t, client)
	if second.Freed == 0 {
		t.Fatal("a condemned object was not freed by the next cycle")
	}
	if tracked(client, object) {
		t.Fatal("a freed object is still tracked")
	}
	if after := client.arena.used(); after >= before {
		t.Fatalf("the arena did not shrink: %d bytes before, %d after", before, after)
	}
}

// A word of guest memory that names an object is the only evidence the
// collector has that the guest still holds it, and it has to be enough
// wherever it is: the platform's own arena is scanned as a root exactly
// because the module's statics live there.
func TestJavaCollectorKeepsAnObjectAGuestWordNames(t *testing.T) {
	client := fixtureClient(t)
	object := newCollectableObject(t, client, "java/lang/Object")
	slot, err := client.allocate(4)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.writeWord(slot, object); err != nil {
		t.Fatal(err)
	}
	for cycle := 0; cycle < 3; cycle++ {
		collect(t, client)
	}
	if !tracked(client, object) {
		t.Fatal("an object a guest word names was freed")
	}

	// And once nothing names it, it goes.
	if err := client.writeWord(slot, 0); err != nil {
		t.Fatal(err)
	}
	collect(t, client)
	collect(t, client)
	if tracked(client, object) {
		t.Fatal("an object nothing names any more was kept")
	}
}

// An interior pointer is what a field access actually holds: the guest loads
// the block out of the object and indexes from there, so the block's address
// is in a register far more often than the object's.
func TestJavaCollectorKeepsAnObjectNamedByItsFieldBlock(t *testing.T) {
	client := fixtureClient(t)
	object := newCollectableObject(t, client, "java/lang/Object")
	record := client.javaRuntimeState().objects[object]
	if record.blockSize == 0 {
		t.Fatal("the object was tracked without a field block")
	}
	slot, err := client.allocate(4)
	if err != nil {
		t.Fatal(err)
	}
	// Four bytes into the block, which is where field one lives.
	if err := client.writeWord(slot, record.block+4); err != nil {
		t.Fatal(err)
	}
	collect(t, client)
	collect(t, client)
	if !tracked(client, object) {
		t.Fatal("an object named by a pointer into its fields was freed")
	}
}

// Two objects that reference only each other are reached by nothing, which is
// the whole reason the collector traces rather than counts.
func TestJavaCollectorReclaimsACycle(t *testing.T) {
	client := fixtureClient(t)
	left := newCollectableObject(t, client, "java/lang/Object")
	right := newCollectableObject(t, client, "java/lang/Object")
	leftBlock := client.javaRuntimeState().objects[left].block
	rightBlock := client.javaRuntimeState().objects[right].block
	if err := client.writeWord(leftBlock, right); err != nil {
		t.Fatal(err)
	}
	if err := client.writeWord(rightBlock, left); err != nil {
		t.Fatal(err)
	}
	collect(t, client)
	collect(t, client)
	if tracked(client, left) || tracked(client, right) {
		t.Fatal("a cycle of dead objects was kept alive by its own references")
	}
}

// The first of the three payload edges no guest word expresses. A vector holds
// its elements in this platform's own map, so an element the guest reaches only
// through the vector is named nowhere in guest memory.
func TestJavaCollectorFollowsAVectorToItsElements(t *testing.T) {
	client := fixtureClient(t)
	runtime := client.javaRuntimeState()
	vector := newCollectableObject(t, client, "java/util/Vector")
	element := newCollectableObject(t, client, "java/lang/Object")
	runtime.vectors[vector] = []uint32{element}
	runtime.jlet = vector

	collect(t, client)
	collect(t, client)
	if !tracked(client, element) {
		t.Fatal("an element only the vector names was freed")
	}

	runtime.jlet = 0
	collect(t, client)
	collect(t, client)
	if tracked(client, vector) || tracked(client, element) {
		t.Fatal("a dead vector and its element were kept")
	}
	if _, held := runtime.vectors[vector]; held {
		t.Fatal("the vector's contents outlived the object that held them")
	}
}

// The second edge: a container names its children, and an input-method handler
// the listener it was told to hand characters to.
func TestJavaCollectorFollowsAWidgetToItsChildrenAndListener(t *testing.T) {
	client := fixtureClient(t)
	runtime := client.javaRuntimeState()
	container := newCollectableObject(t, client, "java/lang/Object")
	child := newCollectableObject(t, client, "java/lang/Object")
	listener := newCollectableObject(t, client, "java/lang/Object")
	widget := client.javaWidgetState(container)
	widget.children = []uint32{child}
	widget.listener = listener
	runtime.jlet = container

	collect(t, client)
	collect(t, client)
	if !tracked(client, child) || !tracked(client, listener) {
		t.Fatal("a widget's children or listener were freed while the widget lived")
	}
}

func TestJavaCollectorKeepsTheFocusedShownTextWidgetGraph(t *testing.T) {
	client := fixtureClient(t)
	runtime := client.javaRuntimeState()
	shell := newCollectableObject(t, client, "org/kwis/msp/lwc/ShellComponent")
	field := newCollectableObject(t, client, "org/kwis/msp/lwc/TextFieldComponent")
	handler := newCollectableObject(t, client, javaInputMethodHandlerClass)
	listener := newCollectableObject(t, client, "java/lang/Object")
	*client.javaWidgetState(shell) = javaWidget{
		kind: javaWidgetShell, shown: true, children: []uint32{field},
	}
	*client.javaWidgetState(field) = javaWidget{
		kind: javaWidgetTextField, parent: shell, inputHandler: handler, focused: true,
	}
	*client.javaWidgetState(handler) = javaWidget{listener: listener}
	runtime.focusedWidget = field

	for cycle := 0; cycle < 3; cycle++ {
		collect(t, client)
	}
	for name, object := range map[string]uint32{
		"shell": shell, "field": field, "handler": handler, "listener": listener,
	} {
		if !tracked(client, object) {
			t.Fatalf("%s was freed while the focused shown field retained it", name)
		}
	}

	runtime.widgets[shell].shown = false
	runtime.focusedWidget = 0
	collect(t, client)
	collect(t, client)
	if tracked(client, shell) || tracked(client, field) || tracked(client, handler) || tracked(client, listener) {
		t.Fatal("an unshown and unfocused widget graph was retained")
	}
}

func TestJavaCollectorReleasesTitleDrawnFocusWhenTheGameDropsIt(t *testing.T) {
	client := fixtureClient(t)
	runtime := client.javaRuntimeState()
	field := newCollectableObject(t, client, "org/kwis/msp/lwc/TextBoxComponent")
	*client.javaWidgetState(field) = javaWidget{kind: javaWidgetTextBox, focused: true}
	runtime.focusedWidget = field
	root, err := client.allocate(4)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.writeWord(root, field); err != nil {
		t.Fatal(err)
	}
	collect(t, client)
	collect(t, client)
	if !tracked(client, field) {
		t.Fatal("the guest still holds its field")
	}
	if err := client.writeWord(root, 0); err != nil {
		t.Fatal(err)
	}
	collect(t, client)
	collect(t, client)
	if tracked(client, field) || runtime.focusedWidget != 0 {
		t.Fatalf("released field tracked=%v focus=%#x", tracked(client, field), runtime.focusedWidget)
	}
}

// The third: a wrapper stands for another object's sink, and a stream for the
// File it was opened on. Neither relationship is a word in guest memory.
func TestJavaCollectorFollowsWrapperAndFileBindings(t *testing.T) {
	client := fixtureClient(t)
	runtime := client.javaRuntimeState()
	wrapper := newCollectableObject(t, client, "java/lang/Object")
	sink := newCollectableObject(t, client, "java/lang/Object")
	file := newCollectableObject(t, client, javaFileClass)
	runtime.wrapped[wrapper] = sink
	runtime.streamFiles[wrapper] = file
	runtime.jlet = wrapper

	collect(t, client)
	collect(t, client)
	if !tracked(client, sink) {
		t.Fatal("a sink only its wrapper names was freed")
	}
	if !tracked(client, file) {
		t.Fatal("a File only the stream opened on it names was freed")
	}
}

// A surface is the payload that costs the most to leak — java_stream.go's note
// about a title filling the surface region is about exactly this — and the one
// most easily released too early, because two Images may be over one surface.
func TestJavaCollectorReleasesASurfaceOnlyWhenNothingHoldsIt(t *testing.T) {
	client := fixtureClient(t)
	runtime := client.javaRuntimeState()
	surface, err := client.newFramebuffer(8, 8, false)
	if err != nil {
		t.Fatal(err)
	}
	first := newCollectableObject(t, client, javaImageClass)
	second := newCollectableObject(t, client, javaImageClass)
	runtime.images[first] = surface.handle
	runtime.images[second] = surface.handle
	runtime.jlet = second

	collect(t, client)
	stats := collect(t, client)
	if tracked(client, first) {
		t.Fatal("a dead Image was kept")
	}
	if stats.Surfaces != 0 {
		t.Fatal("a surface another Image still holds was released")
	}
	if client.framebuffer(surface.handle) == nil {
		t.Fatal("the surface was released while an alias held it")
	}

	runtime.jlet = 0
	collect(t, client)
	stats = collect(t, client)
	if stats.Surfaces != 1 {
		t.Fatalf("the surface nothing holds was not released: %d released", stats.Surfaces)
	}
	if client.framebuffer(surface.handle) != nil {
		t.Fatal("the surface survived the last Image that held it")
	}
}

// The decode cache is a holder in its own right: it hands the same surface to
// the next Image built from that picture, so a collection must not take it.
func TestJavaCollectorKeepsASurfaceTheDecodeCacheHolds(t *testing.T) {
	client := fixtureClient(t)
	runtime := client.javaRuntimeState()
	surface, err := client.newFramebuffer(8, 8, false)
	if err != nil {
		t.Fatal(err)
	}
	image := newCollectableObject(t, client, javaImageClass)
	runtime.images[image] = surface.handle
	runtime.decodedImages = map[string]uint32{"name:sprites": surface.handle}

	collect(t, client)
	stats := collect(t, client)
	if tracked(client, image) {
		t.Fatal("a dead Image was kept")
	}
	if stats.Surfaces != 0 {
		t.Fatal("the decode cache's surface was released out from under it")
	}
	if client.framebuffer(surface.handle) == nil {
		t.Fatal("the cached surface is gone")
	}
}

// A File object nothing holds is one the language would have closed on the
// handset, and a close here has to flush: a write that never reached the store
// is a save the player loses.
func TestJavaCollectorClosesAFileNothingHolds(t *testing.T) {
	client := fixtureClient(t)
	client.saveStore = backend.NewDirectorySaveStore(t.TempDir())
	runtime := client.javaRuntimeState()
	handle := client.openFile("collector.sav", fileOpenWriteTruncate)
	if handle < 0 {
		t.Fatal("the fixture file would not open")
	}
	client.files[uint32(handle)].data = []byte("progress")
	client.files[uint32(handle)].dirty = true

	first := newCollectableObject(t, client, javaFileClass)
	second := newCollectableObject(t, client, javaFileClass)
	runtime.files[first] = uint32(handle)
	runtime.files[second] = uint32(handle)
	runtime.jlet = second

	collect(t, client)
	stats := collect(t, client)
	if stats.Files != 0 {
		t.Fatal("a file another object still stands for was closed")
	}
	if client.files[uint32(handle)] == nil {
		t.Fatal("the file was closed while an alias held it")
	}

	runtime.jlet = 0
	collect(t, client)
	stats = collect(t, client)
	if stats.Files != 1 {
		t.Fatalf("the file nothing holds was not closed: %d closed", stats.Files)
	}
	if client.files[uint32(handle)] != nil {
		t.Fatal("the file survived the last object that stood for it")
	}
	if stored, found := client.readFile("collector.sav"); !found || string(stored) != "progress" {
		t.Fatalf("the close did not flush: found=%v content=%q", found, stored)
	}
}

// A platform call that has built an object and not yet handed it over holds it
// in a Go local, which the scan cannot see. The pin is what stands in for that
// frame, and it is what makes a collection raised by a full arena safe.
func TestJavaCollectorKeepsWhatAPlatformCallIsStillBuilding(t *testing.T) {
	client := fixtureClient(t)
	mark := client.javaPinMark()
	object, err := newTestObject(t, client, "java/lang/Object")
	if err != nil {
		t.Fatal(err)
	}
	collect(t, client)
	collect(t, client)
	if !tracked(client, object) {
		t.Fatal("an object the call that built it still holds was freed")
	}
	client.releaseJavaPins(mark)
	collect(t, client)
	collect(t, client)
	if tracked(client, object) {
		t.Fatal("an object was kept after the call that built it returned")
	}
}

// A call the platform makes into the title — a callback, a class initialiser,
// a key's hashCode — runs on a thread derived from the one it was made on, and
// what the title's code holds in that call's registers is live. A collection
// raised inside the call, the arena refusing a block, reads them as it reads
// the root thread's: an object held there and nowhere else survives two
// cycles in a row.
func TestJavaCollectorKeepsWhatANestedCallHoldsInARegister(t *testing.T) {
	client := fixtureClient(t)
	object := newCollectableObject(t, client, "java/lang/Object")
	// adds r4, r0, #0; movs r0, #0; svc #1; adds r0, r4, #0; bx lr
	code := installThumbAt(t, client, 0, 0x1c04, 0x2000, 0xdf01, 0x1c20, 0x4770)
	reached, kept := false, false
	handler := func(context.Context, *armcore.Thread, armcore.SupervisorCall) error {
		collect(t, client)
		collect(t, client)
		reached, kept = true, tracked(client, object)
		return nil
	}
	summary, err := client.core.Call(context.Background(), client.thread, code, returnAddress, []uint32{object}, handler)
	if err != nil {
		t.Fatal(err)
	}
	if !reached {
		t.Fatal("the nested call never reached its collection")
	}
	if !kept {
		t.Fatal("an object a nested call holds only in a register was freed under it")
	}
	if answer := summary.Context.Registers[0]; answer != object {
		t.Fatalf("the call answered %#x, want the object %#x it held", answer, object)
	}
	// Once the call has returned nothing holds it, and it goes.
	collect(t, client)
	collect(t, client)
	if tracked(client, object) {
		t.Fatal("an object was kept after the call that held it returned")
	}
}

// The platform's own handles are roots. A card the display is showing is not
// named by any guest word between frames, and freeing it ends the title.
func TestJavaCollectorKeepsThePlatformsOwnHandles(t *testing.T) {
	client := fixtureClient(t)
	runtime := client.javaRuntimeState()
	card := newCollectableObject(t, client, "java/lang/Object")
	singleton := newCollectableObject(t, client, "java/lang/Object")
	serial := newCollectableObject(t, client, "java/lang/Object")
	locked := newCollectableObject(t, client, "java/lang/Object")
	runtime.card = card
	runtime.singletons["display"] = singleton
	runtime.serial = []uint32{serial}
	runtime.monitors[locked] = &javaMonitor{count: 1, platform: true}

	collect(t, client)
	collect(t, client)
	for name, object := range map[string]uint32{
		"card": card, "singleton": singleton, "callSerially": serial, "held monitor": locked,
	} {
		if !tracked(client, object) {
			t.Fatalf("the %s the platform holds was freed", name)
		}
	}
}

// The second trigger. Growth alone leaves a title that fills a region between
// two cycles with an allocation it cannot make and objects that are already
// unreachable.
func TestJavaAllocationFailureRunsACollectionAndTheRetrySucceeds(t *testing.T) {
	client := fixtureClient(t)
	// Fill the surface region, then let go of everything.
	var images []uint32
	for {
		surface, err := client.newFramebuffer(256, 256, false)
		if err != nil {
			break
		}
		image := newCollectableObject(t, client, javaImageClass)
		client.javaRuntimeState().images[image] = surface.handle
		images = append(images, image)
		if len(images) > 4096 {
			t.Fatal("the surface region did not fill")
		}
	}
	if len(images) == 0 {
		t.Fatal("no surface could be allocated at all")
	}
	// One cycle to condemn them; the allocation below is what runs the second.
	collect(t, client)

	surface, err := client.newFramebuffer(256, 256, false)
	if err != nil {
		t.Fatalf("an allocation that a collection would have made room for failed: %v", err)
	}
	if surface == nil {
		t.Fatal("no surface came back")
	}
}

// Cached pixels may outlive their Image objects, but must not prevent a new
// image allocation once the bounded surface region fills.
func TestJavaSurfacePressureEvictsOnlyUnusedDecodedImages(t *testing.T) {
	client := fixtureClient(t)
	client.surfaces = newArena(surfaceBase, 3*128)
	runtime := client.javaRuntimeState()
	runtime.decodedImages = make(map[string]uint32)
	var handles []uint32
	for _, key := range []string{"unused", "image", "graphics"} {
		surface, err := client.newFramebuffer(8, 8, false)
		if err != nil {
			t.Fatal(err)
		}
		runtime.decodedImages[key] = surface.handle
		handles = append(handles, surface.handle)
	}
	image := newCollectableObject(t, client, javaImageClass)
	runtime.images[image] = handles[1]
	runtime.jlet = image
	graphics := newCollectableObject(t, client, javaGraphicsClass)
	runtime.graphics[graphics] = newJavaGraphicsState(handles[2])
	runtime.card = graphics
	// Two keys can point to one cached surface; both must disappear on eviction.
	runtime.decodedImages["alias"] = handles[0]
	replacement, err := client.newFramebuffer(8, 8, false)
	if err != nil {
		t.Fatalf("unused cache prevented allocation: %v", err)
	}
	if replacement == nil {
		t.Fatal("missing replacement surface")
	}
	for _, key := range []string{"unused", "alias"} {
		if _, ok := runtime.decodedImages[key]; ok {
			t.Fatalf("stale cache entry %s", key)
		}
	}
	for _, key := range []string{"image", "graphics"} {
		if handle, ok := runtime.decodedImages[key]; !ok || client.framebuffer(handle) == nil {
			t.Fatalf("live %s surface lost", key)
		}
	}
	if _, err := client.newFramebuffer(8, 8, false); err == nil {
		t.Fatal("live surfaces did not retain the allocation bound")
	}
}

func TestJavaEvictedImageCanBeDecodedAgain(t *testing.T) {
	client := fixtureClient(t)
	client.surfaces = newArena(surfaceBase, 2*128)
	encoded := encodedTestImage(t, 8, 8)
	key := imageDigestKey(encoded)
	object, err := client.newSharedJavaImage(key, encoded)
	if err != nil {
		t.Fatal(err)
	}
	original, err := client.javaImageSurface(object)
	if err != nil {
		t.Fatal(err)
	}
	pixels := append([]uint16(nil), original.pixels...)
	client.releaseJavaPins(0)
	collect(t, client)
	collect(t, client)
	// Occupy the remaining half, then force eviction of the cache-only image.
	if _, err := client.newFramebuffer(8, 8, false); err != nil {
		t.Fatal(err)
	}
	replacement, err := client.newFramebuffer(8, 8, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := client.javaRun.decodedImages[key]; ok {
		t.Fatal("cache retained a reused surface")
	}
	client.releaseSurface(replacement)
	reloaded, err := client.newSharedJavaImage(key, encoded)
	if err != nil {
		t.Fatal(err)
	}
	surface, err := client.javaImageSurface(reloaded)
	if err != nil {
		t.Fatal(err)
	}
	for i, pixel := range pixels {
		if surface.pixels[i] != pixel {
			t.Fatalf("reloaded pixel %d changed", i)
		}
	}
}

// A cache hit keeps its handle in a Go local while allocating the Image
// object. Data-arena collection must not evict that not-yet-bound surface.
func TestJavaDataPressureKeepsDecodedCacheHandles(t *testing.T) {
	client := fixtureClient(t)
	surface, err := client.newFramebuffer(8, 8, false)
	if err != nil {
		t.Fatal(err)
	}
	client.javaRuntimeState().decodedImages = map[string]uint32{"pending": surface.handle}
	client.collectForAllocation()
	if client.framebuffer(surface.handle) != surface {
		t.Fatal("data pressure evicted a pending cache handle")
	}
}

// A hashtable holds its keys and values on this side, and an enumeration what
// it walks: the collector follows both, and drops what they held with them.
func TestJavaCollectorFollowsAHashtableAndAnEnumeration(t *testing.T) {
	client := fixtureClient(t)
	runtime := client.javaRuntimeState()
	table := newCollectableObject(t, client, javaHashtableClass)
	key := newCollectableObject(t, client, "java/lang/Object")
	value := newCollectableObject(t, client, "java/lang/Object")
	runtime.hashtables[table] = &javaHashtable{buckets: [][]javaHashEntry{{{hash: 1, key: key, value: value}}}, count: 1}
	walk := newCollectableObject(t, client, javaHashtableEnumeratorClass)
	item := newCollectableObject(t, client, "java/lang/Object")
	runtime.enumerations[walk] = &javaEnumeration{items: []uint32{item}}
	holder := newCollectableObject(t, client, javaVectorClass)
	runtime.vectors[holder] = []uint32{table, walk}
	runtime.jlet = holder

	collect(t, client)
	collect(t, client)
	for _, object := range []uint32{table, key, value, walk, item} {
		if !tracked(client, object) {
			t.Fatalf("%#x, which only a hashtable or an enumeration names, was freed", object)
		}
	}

	runtime.jlet = 0
	collect(t, client)
	collect(t, client)
	if tracked(client, key) || tracked(client, item) {
		t.Fatal("what a dead hashtable and enumeration held was kept")
	}
	if runtime.hashtables[table] != nil || runtime.enumerations[walk] != nil {
		t.Fatal("a table's or an enumeration's contents outlived the object")
	}
}

// A wrapper over a title's own stream reads through that stream's object and
// hands its `read([BII)` a buffer this platform allocated once. Neither is
// named by any guest word once the wrapper is built — the wrapper's constructor
// is native — so the wrapper is the only thing that keeps them, and freeing
// them under it hands the title's `read` a zeroed receiver and a buffer some
// other object now owns.
func TestJavaCollectorKeepsAWrappedGuestStreamsSourceAndBuffer(t *testing.T) {
	client := fixtureClient(t)
	runtime := client.javaRuntimeState()
	wrapper := newCollectableObject(t, client, "java/lang/Object")
	source := newCollectableObject(t, client, "java/lang/Object")
	buffer, err := client.newJavaByteArray(make([]byte, javaStreamPull))
	if err != nil {
		t.Fatal(err)
	}
	client.releaseJavaPins(0)
	stream := &javaStream{Name: "s", Source: &javaStreamSource{Object: source, Buffer: buffer}}
	runtime.streams[wrapper] = stream
	runtime.streams[source] = stream
	runtime.jlet = wrapper

	collect(t, client)
	collect(t, client)
	if !tracked(client, source) {
		t.Fatal("the title's own stream behind a live wrapper was freed")
	}
	if !tracked(client, buffer) {
		t.Fatal("the buffer a live wrapper reads its source through was freed")
	}

	// Dropping the wrapper lets all three go: the edge is the wrapper's, not a
	// root of its own.
	runtime.jlet = 0
	collect(t, client)
	collect(t, client)
	for name, object := range map[string]uint32{"wrapper": wrapper, "source": source, "buffer": buffer} {
		if tracked(client, object) {
			t.Errorf("the %s outlived the wrapper that held it", name)
		}
	}
}
