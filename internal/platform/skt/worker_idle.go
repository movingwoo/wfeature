package skt

import "github.com/movingwoo/wfeature/internal/jvm"

type workerIntField struct {
	key  string
	want int32
}

func workerInts(read *jvm.YieldObservation, object *jvm.Object, fields []workerIntField) bool {
	if object == nil {
		return false
	}
	for _, field := range fields {
		value, ok := read.Field(object, field.key)
		if !ok || value != jvm.IntValue(field.want) {
			return false
		}
	}
	return true
}

func workerReference(read *jvm.YieldObservation, object *jvm.Object, key, class string) *jvm.Object {
	if object == nil {
		return nil
	}
	value, ok := read.Field(object, key)
	if !ok {
		return nil
	}
	target, err := value.Reference()
	if err != nil || target == nil || target.ClassName != class {
		return nil
	}
	return target
}

// At this yield the map increments its zero counter, then resets it and the
// frame divider. State 5 with no pending redraw goes straight to the exit test.
func mapWorkerIdle(read *jvm.YieldObservation, receiver *jvm.Object, pc int) bool {
	return pc == 3 && read != nil && receiver != nil && receiver.ClassName == "d" &&
		workerInts(read, receiver, []workerIntField{
			{"d.an:B", 5}, {"d.ez:Z", 0}, {"d.gi:Z", 0}, {"d.ga:I", 0}, {"d.f5:B", 0},
		})
}

// This frame branch uses 50 as a sentinel. The other yield in the same
// method polls the guest clock. In the save list, q.x increments Q on every
// trip until it saturates and q.c clears ten dirty rectangles before merging
// them. A pending key, dialog, or nonempty rectangle needs that trip.
func saveListWorkerIdle(read *jvm.YieldObservation, receiver *jvm.Object, pc int) bool {
	if pc != 22 || read == nil || receiver == nil || receiver.ClassName != "e" {
		return false
	}
	if !workerInts(read, receiver, []workerIntField{
		{"e.N:I", 11}, {"e.an:I", 0}, {"e.h:Z", 0}, {"e.aj:I", -1}, {"e.z:Z", 0},
	}) {
		return false
	}
	model := workerReference(read, receiver, "e.c:Lb;", "b")
	if !workerInts(read, model, []workerIntField{{"b.bN:B", 50}}) || workerReference(read, model, "b.t:Le;", "e") != receiver {
		return false
	}
	panel := workerReference(read, model, "b.ai:Lq;", "q")
	dialog := workerReference(read, model, "b.bn:Li;", "i")
	if workerReference(read, panel, "q.f:Lb;", "b") != model || !workerInts(read, dialog, []workerIntField{{"i.s:Z", 0}}) {
		return false
	}
	if !workerInts(read, panel, []workerIntField{
		{"q.n:I", 4}, {"q.t:B", 1}, {"q.Q:I", 10000}, {"q.O:I", -100}, {"q.F:I", -100},
		{"q.B:Z", 0}, {"q.D:Z", 0}, {"q.H:I", 0}, {"q.K:Z", 1},
	}) {
		return false
	}
	regions := workerReference(read, panel, "q.M:[Lx;", "[Lx;")
	if regions == nil {
		return false
	}
	array, ok := regions.Native.(*jvm.Array)
	if !ok || array == nil || array.Component != (jvm.Type{Kind: jvm.TypeReference, ClassName: "x"}) || array.Length() != 10 {
		return false
	}
	for index := range 10 {
		value, err := read.Element(array, index)
		if err != nil {
			return false
		}
		rect, err := value.Reference()
		if err != nil || rect == nil || rect.ClassName != "x" || !workerInts(read, rect, []workerIntField{
			{"x.a:I", 0}, {"x.d:I", 0}, {"x.c:I", 0}, {"x.b:I", 0},
		}) {
			return false
		}
	}
	return true
}
