package wipi

import (
	"fmt"

	"github.com/movingwoo/wfeature/internal/api/midp"
	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/jvm"
)

// definitions is the WIPI Java surface the local corpus links against, and
// beyond it only the storage classes, whose members are declared as the
// specification has them: `File`, `FileSystem` and `org.kwis.msp.db` are where
// a title keeps its progress, and a member missing there fails a save rather
// than a screen. Each class with a MIDP counterpart names it as its superclass,
// so a member the two share is inherited rather than declared twice: the whole
// of `Graphics` below is the handful of calls MIDP does not have.
func definitions(vibrator *backend.Vibrator) []jvm.ClassDefinition {
	return []jvm.ClassDefinition{
		eventQueueDefinition(),
		jletDefinition(),
		displayDefinition(),
		cardDefinition(),
		{Name: componentClass, SuperName: "java/lang/Object", Access: publicMethod | jvm.AccessAbstract},
		{Name: containerComponentClass, SuperName: componentClass, Access: publicMethod},
		{Name: shellComponentClass, SuperName: containerComponentClass, Access: publicMethod},
		annunciatorDefinition(),
		graphicsDefinition(),
		imageDefinition(),
		fontDefinition(),
		backLightDefinition(),
		{Name: HandsetPropertyClass, SuperName: jvm.ObjectClass, Access: jvm.AccessPublic, Methods: []jvm.MethodDefinition{
			{Name: "<init>", Descriptor: "()V", Access: publicMethod, Body: superInit(jvm.ObjectClass, "()V")},
			{Name: "getSystemProperty", Descriptor: "(Ljava/lang/String;)Ljava/lang/String;", Access: publicStaticNat},
			{Name: "setSystemProperty", Descriptor: "(Ljava/lang/String;Ljava/lang/String;)Z", Access: publicStatic, Body: answerBool(false)},
		}},
		{Name: VolumeClass, SuperName: "java/lang/Object", Access: jvm.AccessPublic, Methods: []jvm.MethodDefinition{
			{Name: "set", Descriptor: "(I)V", Access: publicStaticNat},
			{Name: "get", Descriptor: "()I", Access: publicStaticNat},
		}},
		fileDefinition(),
		fileSystemDefinition(),
		dataBaseExceptionDefinition(DataBaseExceptionClass),
		dataBaseExceptionDefinition(DataBaseRecordExceptionClass),
		dataFilterDefinition(),
		dataComparatorDefinition(),
		dataBaseDefinition(),
		clipDefinition(),
		playListenerDefinition(),
		playerDefinition(),
		vibratorDefinition(vibrator),
		networkDefinition(),
		socketDefinition(),
		urlDefinition(),
	}
}

// eventQueueDefinition publishes the constants a Card's keyNotify is read
// against. The game keys are the numbers MIDP uses for the same directions,
// which is why the platform's own key table serves both.
func eventQueueDefinition() jvm.ClassDefinition {
	return jvm.ClassDefinition{
		Name:      EventQueueClass,
		SuperName: "java/lang/Object",
		Access:    jvm.AccessPublic,
		Fields: []jvm.FieldDefinition{
			{Name: "KEY_EVENT", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(1)},
			{Name: "KEY_PRESSED", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(1)},
			{Name: "KEY_RELEASED", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(2)},
			{Name: "KEY_REPEATED", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(3)},
			{Name: "KEY_TYPED", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(4)},
			{Name: "UP", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(1)},
			{Name: "LEFT", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(2)},
			{Name: "RIGHT", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(5)},
			{Name: "DOWN", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(6)},
			{Name: "FIRE", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(8)},
			{Name: "GAME_A", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(9)},
			{Name: "GAME_B", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(10)},
			{Name: "GAME_C", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(11)},
			{Name: "GAME_D", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(12)},
			{Name: "CLEAR", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(99)},
			// The specification's values, and for the first two the codes the
			// platform hands a Card for the two soft keys.
			{Name: "SOFT1", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(90)},
			{Name: "SOFT2", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(91)},
			{Name: "SOFT3", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(92)},
			{Name: "KEY_NUM0", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(48)},
			{Name: "KEY_NUM1", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(49)},
			{Name: "KEY_NUM2", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(50)},
			{Name: "KEY_NUM3", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(51)},
			{Name: "KEY_NUM4", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(52)},
			{Name: "KEY_NUM5", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(53)},
			{Name: "KEY_NUM6", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(54)},
			{Name: "KEY_NUM7", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(55)},
			{Name: "KEY_NUM8", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(56)},
			{Name: "KEY_NUM9", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(57)},
			{Name: "KEY_STAR", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(42)},
			{Name: "KEY_POUND", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(35)},
		},
		Methods: []jvm.MethodDefinition{
			{Name: "<init>", Descriptor: "()V", Access: publicMethod, Body: superInit("java/lang/Object", "()V")},
		},
	}
}

// jletDefinition is the WIPI application class. It extends MIDlet so that the
// lifecycle a Host already drives — construct, start, pause, destroy — reaches
// a Jlet unchanged; what it adds is the argument array WIPI hands startApp and
// the two statics a title uses to find itself.
func jletDefinition() jvm.ClassDefinition {
	return jvm.ClassDefinition{
		Name:      JletClass,
		SuperName: midp.MIDletClass,
		Access:    jvm.AccessPublic | jvm.AccessAbstract,
		Fields: []jvm.FieldDefinition{
			{Name: "ACTIVE", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(1)},
			{Name: "PAUSED", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(2)},
			{Name: "DESTROYED", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(3)},
		},
		Methods: []jvm.MethodDefinition{
			{Name: "<init>", Descriptor: "()V", Access: protectedMethod, Body: jletInit},
			// The MIDlet lifecycle, translated. A Host calls the left-hand
			// side and the title implements the right-hand side; the two
			// pauseApp and destroyApp shapes are the same, so only the start
			// needs a body of its own.
			{Name: "startApp", Descriptor: "()V", Access: protectedMethod, Body: jletStartApp},
			{Name: "startApp", Descriptor: "([Ljava/lang/String;)V", Access: jvm.AccessProtected | jvm.AccessAbstract},
			{Name: "pauseApp", Descriptor: "()V", Access: protectedMethod, Body: doNothing},
			{Name: "resumeApp", Descriptor: "()V", Access: protectedMethod, Body: doNothing},
			{Name: "destroyApp", Descriptor: "(Z)V", Access: jvm.AccessProtected | jvm.AccessAbstract},
			{Name: "notifyDestroyed", Descriptor: "()V", Access: publicMethod, Body: forwardSpecial(midp.MIDletClass, "notifyDestroyed", "()V")},
			{Name: "getAppProperty", Descriptor: "(Ljava/lang/String;)Ljava/lang/String;", Access: publicMethod, Body: forwardSpecial(midp.MIDletClass, "getAppProperty", "(Ljava/lang/String;)Ljava/lang/String;")},
			{Name: "getActiveJlet", Descriptor: "()Lorg/kwis/msp/lcdui/Jlet;", Access: publicStaticNat},
			{Name: "getCurrentJlet", Descriptor: "()Lorg/kwis/msp/lcdui/Jlet;", Access: publicStaticNat},
			{Name: "getCurrentProgramID", Descriptor: "()I", Access: publicMethod, Body: answerInt(0)},
			{Name: "getEventQueue", Descriptor: "()Lorg/kwis/msp/lcdui/EventQueue;", Access: publicNative},
		},
	}
}

func jletInit(call *jvm.Invocation, arguments []jvm.Value) (jvm.Value, error) {
	object, err := receiver(arguments)
	if err != nil {
		return jvm.VoidValue(), err
	}
	if _, err := call.InvokeSpecial(object, midp.MIDletClass, "<init>", "()V"); err != nil {
		return jvm.VoidValue(), err
	}
	return jvm.VoidValue(), nil
}

// jletStartApp is the MIDlet entry point translated into the WIPI one. The
// argument array is what `System.execute` would have passed and nothing here
// executes a program with arguments, so it is empty rather than null: the
// specification hands one over and a title that reads its length would fail on
// the other answer.
func jletStartApp(call *jvm.Invocation, arguments []jvm.Value) (jvm.Value, error) {
	object, err := receiver(arguments)
	if err != nil {
		return jvm.VoidValue(), err
	}
	empty, err := call.VM().NewArray(jvm.Type{Kind: jvm.TypeReference, ClassName: "java/lang/String"}, 0)
	if err != nil {
		return jvm.VoidValue(), err
	}
	_, err = call.InvokeVirtual(object, "startApp", "([Ljava/lang/String;)V", jvm.ReferenceValue(empty))
	return jvm.VoidValue(), err
}

// displayDefinition is the WIPI screen. It extends the MIDP Display so the one
// display object a session owns answers both vocabularies, and the card stack
// is the platform's: pushCard is what setCurrent is here.
func displayDefinition() jvm.ClassDefinition {
	return jvm.ClassDefinition{
		Name:      DisplayClass,
		SuperName: midp.DisplayClass,
		Access:    jvm.AccessPublic,
		Methods: []jvm.MethodDefinition{
			{Name: "getDefaultDisplay", Descriptor: "()Lorg/kwis/msp/lcdui/Display;", Access: publicStaticNat},
			{Name: "getDisplay", Descriptor: "(Ljava/lang/String;)Lorg/kwis/msp/lcdui/Display;", Access: publicStaticNat},
			{Name: "pushCard", Descriptor: "(Lorg/kwis/msp/lcdui/Card;)V", Access: publicNative},
			{Name: "popCard", Descriptor: "()Lorg/kwis/msp/lcdui/Card;", Access: publicNative},
			{Name: "removeCard", Descriptor: "(Lorg/kwis/msp/lcdui/Card;)Z", Access: publicNative},
			{Name: "removeAllCards", Descriptor: "()V", Access: publicNative},
			{Name: "countCard", Descriptor: "()I", Access: publicNative},
			{Name: "getWidth", Descriptor: "()I", Access: publicNative},
			{Name: "getHeight", Descriptor: "()I", Access: publicNative},
			{Name: "flush", Descriptor: "()V", Access: publicNative},
			{Name: "callSerially", Descriptor: "(Ljava/lang/Runnable;)V", Access: publicMethod, Body: forwardSpecial(midp.DisplayClass, "callSerially", "(Ljava/lang/Runnable;)V")},
			// The timeout form runs on the same queue: this platform takes one
			// serial Runnable per Host pass, so a delay it cannot honour is
			// better spent than refused.
			{Name: "callSerially", Descriptor: "(Ljava/lang/Runnable;I)V", Access: publicMethod, Body: callSeriallyTimeout},
			// getGameAction is a static here and an instance method on a MIDP
			// Canvas, and the mapping is the platform's one table.
			{Name: "getGameAction", Descriptor: "(I)I", Access: publicStaticNat},
			{Name: "getKeyCode", Descriptor: "(I)I", Access: publicStaticNat},
			{Name: "getKeyName", Descriptor: "(I)Ljava/lang/String;", Access: publicStaticNat},
			{Name: "isDoubleBuffered", Descriptor: "()Z", Access: publicMethod, Body: answerBool(true)},
			{Name: "isColor", Descriptor: "()Z", Access: publicMethod, Body: answerBool(true)},
			{Name: "numColors", Descriptor: "()I", Access: publicMethod, Body: answerInt(1 << 24)},
			{Name: "getBitsPerPixel", Descriptor: "()I", Access: publicMethod, Body: answerInt(24)},
			{Name: "hasPointerEvents", Descriptor: "()Z", Access: publicMethod, Body: answerBool(false)},
			{Name: "hasPointerMotionEvents", Descriptor: "()Z", Access: publicMethod, Body: answerBool(false)},
			{Name: "hasRepeatEvents", Descriptor: "()Z", Access: publicMethod, Body: answerBool(true)},
		},
	}
}

func callSeriallyTimeout(call *jvm.Invocation, arguments []jvm.Value) (jvm.Value, error) {
	object, err := receiver(arguments)
	if err != nil {
		return jvm.VoidValue(), err
	}
	if len(arguments) < 3 {
		return jvm.VoidValue(), jvm.Throw("java/lang/IllegalArgumentException", "callSerially takes a Runnable and a timeout")
	}
	return call.InvokeSpecial(object, midp.DisplayClass, "callSerially", "(Ljava/lang/Runnable;)V", arguments[1])
}

// cardDefinition is what a WIPI program draws on. It extends the MIDP Canvas,
// so the platform's paint scheduling, its key delivery and its notion of what
// is on screen all reach a Card unchanged; the two bridges below are where the
// vocabularies differ.
func cardDefinition() jvm.ClassDefinition {
	return jvm.ClassDefinition{
		Name:      CardClass,
		SuperName: midp.CanvasClass,
		Access:    jvm.AccessPublic | jvm.AccessAbstract,
		Fields: []jvm.FieldDefinition{
			{Name: "x", Descriptor: "I", Access: jvm.AccessProtected},
			{Name: "y", Descriptor: "I", Access: jvm.AccessProtected},
			{Name: "w", Descriptor: "I", Access: jvm.AccessProtected},
			{Name: "h", Descriptor: "I", Access: jvm.AccessProtected},
			{Name: "bTrans", Descriptor: "Z", Access: jvm.AccessProtected},
		},
		Methods: []jvm.MethodDefinition{
			{Name: "<init>", Descriptor: "()V", Access: publicMethod, Body: cardInit},
			{Name: "<init>", Descriptor: "(Z)V", Access: publicMethod, Body: cardInit},
			{Name: "<init>", Descriptor: "(Lorg/kwis/msp/lcdui/Display;)V", Access: publicMethod, Body: cardInit},
			{Name: "<init>", Descriptor: "(IIII)V", Access: publicMethod, Body: cardInitBounds},
			{Name: "<init>", Descriptor: "(Lorg/kwis/msp/lcdui/Display;IIII)V", Access: publicMethod, Body: cardInitDisplayBounds},
			{Name: "<init>", Descriptor: "(Lorg/kwis/msp/lcdui/Display;IIIIZ)V", Access: publicMethod, Body: cardInitDisplayBounds},
			// The bridge a Host's paint lands on. A Card overrides paint with
			// the WIPI Graphics in its signature, and the object it is handed
			// is one — see the package comment.
			{Name: "paint", Descriptor: "(Ljavax/microedition/lcdui/Graphics;)V", Access: protectedMethod, Body: cardPaintBridge},
			{Name: "paint", Descriptor: "(Lorg/kwis/msp/lcdui/Graphics;)V", Access: jvm.AccessProtected | jvm.AccessAbstract},
			// The other bridge. MIDP delivers three separate callbacks and
			// WIPI delivers one with the type as its first argument, so each
			// of the three names the type the specification gives it. The key
			// code that arrives here is already the WIPI one — the platform
			// translates it on the way in, because which numbers a handset
			// sends is the platform's answer and not this layer's; see
			// `wipiKeyOfDevice` in `internal/platform/skt`.
			{Name: "keyPressed", Descriptor: "(I)V", Access: protectedMethod, Body: cardKeyBridge(1)},
			{Name: "keyReleased", Descriptor: "(I)V", Access: protectedMethod, Body: cardKeyBridge(2)},
			{Name: "keyRepeated", Descriptor: "(I)V", Access: protectedMethod, Body: cardKeyBridge(3)},
			{Name: "keyNotify", Descriptor: "(II)Z", Access: protectedMethod, Body: answerBool(false)},
			{Name: "pointerNotify", Descriptor: "(III)Z", Access: protectedMethod, Body: answerBool(false)},
			{Name: "showNotify", Descriptor: "(Z)V", Access: protectedMethod, Body: doNothing},
			{Name: "getDisplay", Descriptor: "()Lorg/kwis/msp/lcdui/Display;", Access: publicNative},
			{Name: "getWidth", Descriptor: "()I", Access: publicMethod, Body: forwardSpecial(midp.CanvasClass, "getWidth", "()I")},
			// Not the MIDP Canvas's, which its sibling above does forward to.
			// A Canvas on this vendor reports sixteen rows fewer than the
			// display (`docs/history/skt.md`, "A Canvas here is sixteen rows shorter than
			// the display"), and that is a MIDP quirk every MIDlet in the
			// corpus corrects for by hand. Nothing says a Card carries it, and
			// the three local Jlets lay out against the display, so this
			// answers the display the way `Display.getHeight` beside it does.
			{Name: "getHeight", Descriptor: "()I", Access: publicNative},
			{Name: "getX", Descriptor: "()I", Access: publicMethod, Body: cardField("x")},
			{Name: "getY", Descriptor: "()I", Access: publicMethod, Body: cardField("y")},
			{Name: "isShown", Descriptor: "()Z", Access: publicMethod, Body: forwardSpecial(midp.DisplayableClass, "isShown", "()Z")},
			{Name: "repaint", Descriptor: "()V", Access: publicMethod, Body: forwardSpecial(midp.CanvasClass, "repaint", "()V")},
			{Name: "repaint", Descriptor: "(IIII)V", Access: publicMethod, Body: forwardSpecial(midp.CanvasClass, "repaint", "(IIII)V")},
			{Name: "serviceRepaints", Descriptor: "()V", Access: publicMethod, Body: forwardSpecial(midp.CanvasClass, "serviceRepaints", "()V")},
			{Name: "move", Descriptor: "(II)V", Access: publicNative},
			{Name: "resize", Descriptor: "(II)V", Access: publicNative},
		},
	}
}

// cardFieldKey is the name getfield and putfield give one of Card's four
// bounds fields, which are declared on Card whatever subclass reads them.
func cardFieldKey(name string) string {
	return jvm.HeapField{Class: CardClass, Name: name, Descriptor: "I"}.Key()
}

func cardField(name string) jvm.ContextMethod {
	return func(_ *jvm.Invocation, arguments []jvm.Value) (jvm.Value, error) {
		object, err := receiver(arguments)
		if err != nil {
			return jvm.VoidValue(), err
		}
		if value, ok := object.FieldValue(cardFieldKey(name)); ok {
			return value, nil
		}
		// A checkpoint taken before the bounds were keyed the way getfield
		// keys them holds them under the bare field name.
		if value, ok := object.FieldValue(name); ok {
			return value, nil
		}
		return jvm.IntValue(0), nil
	}
}

func cardInit(call *jvm.Invocation, arguments []jvm.Value) (jvm.Value, error) {
	object, err := receiver(arguments)
	if err != nil {
		return jvm.VoidValue(), err
	}
	if _, err := call.InvokeSpecial(object, midp.CanvasClass, "<init>", "()V"); err != nil {
		return jvm.VoidValue(), err
	}
	return jvm.VoidValue(), setCardBounds(call, object, 0, 0, -1, -1)
}

func cardInitBounds(call *jvm.Invocation, arguments []jvm.Value) (jvm.Value, error) {
	object, err := receiver(arguments)
	if err != nil {
		return jvm.VoidValue(), err
	}
	if _, err := call.InvokeSpecial(object, midp.CanvasClass, "<init>", "()V"); err != nil {
		return jvm.VoidValue(), err
	}
	return jvm.VoidValue(), setCardBoundsFrom(call, object, arguments, 1)
}

func cardInitDisplayBounds(call *jvm.Invocation, arguments []jvm.Value) (jvm.Value, error) {
	object, err := receiver(arguments)
	if err != nil {
		return jvm.VoidValue(), err
	}
	if _, err := call.InvokeSpecial(object, midp.CanvasClass, "<init>", "()V"); err != nil {
		return jvm.VoidValue(), err
	}
	if len(arguments) < 6 {
		return jvm.VoidValue(), setCardBounds(call, object, 0, 0, -1, -1)
	}
	return jvm.VoidValue(), setCardBoundsFrom(call, object, arguments, 2)
}

func setCardBoundsFrom(call *jvm.Invocation, object *jvm.Object, arguments []jvm.Value, start int) error {
	values := make([]int32, 4)
	for index := range values {
		if start+index >= len(arguments) {
			return jvm.Throw("java/lang/IllegalArgumentException", "Card bounds are incomplete")
		}
		value, err := arguments[start+index].Int32()
		if err != nil {
			return err
		}
		values[index] = value
	}
	return setCardBounds(call, object, values[0], values[1], values[2], values[3])
}

// setCardBounds fills the four protected fields a title reads directly. A card
// made without bounds is the whole screen, which is what the two no-size
// constructors mean, and the screen is what the Canvas underneath answers.
func setCardBounds(call *jvm.Invocation, object *jvm.Object, x, y, w, h int32) error {
	if w < 0 || h < 0 {
		width, err := call.InvokeVirtual(object, "getWidth", "()I")
		if err != nil {
			return err
		}
		height, err := call.InvokeVirtual(object, "getHeight", "()I")
		if err != nil {
			return err
		}
		w, _ = width.Int32()
		h, _ = height.Int32()
	}
	// The interpreter's own key and lock, so a subclass's getfield sees these
	// and a title's other threads never meet an unguarded map write.
	object.SetFieldValue(cardFieldKey("x"), jvm.IntValue(x))
	object.SetFieldValue(cardFieldKey("y"), jvm.IntValue(y))
	object.SetFieldValue(cardFieldKey("w"), jvm.IntValue(w))
	object.SetFieldValue(cardFieldKey("h"), jvm.IntValue(h))
	return nil
}

func cardPaintBridge(call *jvm.Invocation, arguments []jvm.Value) (jvm.Value, error) {
	object, err := receiver(arguments)
	if err != nil {
		return jvm.VoidValue(), err
	}
	if len(arguments) < 2 {
		return jvm.VoidValue(), jvm.Throw("java/lang/NullPointerException", "Card.paint has no Graphics")
	}
	_, err = call.InvokeVirtual(object, "paint", "(Lorg/kwis/msp/lcdui/Graphics;)V", arguments[1])
	return jvm.VoidValue(), err
}

func cardKeyBridge(eventType int32) jvm.ContextMethod {
	return func(call *jvm.Invocation, arguments []jvm.Value) (jvm.Value, error) {
		object, err := receiver(arguments)
		if err != nil {
			return jvm.VoidValue(), err
		}
		if len(arguments) < 2 {
			return jvm.VoidValue(), jvm.Throw("java/lang/IllegalArgumentException", "key event has no code")
		}
		_, err = call.InvokeVirtual(object, "keyNotify", "(II)Z", jvm.IntValue(eventType), arguments[1])
		return jvm.VoidValue(), err
	}
}

// graphicsDefinition is the MIDP Graphics plus what WIPI has and MIDP does
// not. Everything a title draws with that both standards share — the fills,
// the lines, the clip, the colour — is MIDP's call underneath; the drawing
// calls among them are declared again here only so that XOR mode reaches them
// (graphics.go), and outside it they forward to MIDP's as they are.
func graphicsDefinition() jvm.ClassDefinition {
	return jvm.ClassDefinition{
		Name:      GraphicsClass,
		SuperName: midp.GraphicsClass,
		Access:    jvm.AccessPublic,
		Fields: []jvm.FieldDefinition{
			{Name: "SOLID", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(StrokeSolid)},
			{Name: "DOTTED", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(StrokeDotted)},
		},
		Methods: []jvm.MethodDefinition{
			{Name: "<init>", Descriptor: "()V", Access: publicMethod, Body: superInit(midp.GraphicsClass, "()V")},
			{Name: "setColor", Descriptor: "(III)V", Access: publicMethod, Body: forwardSpecial(midp.GraphicsClass, "setColor", "(III)V")},
			{Name: "getRedComponent", Descriptor: "()I", Access: publicMethod, Body: midp.GraphicsColorComponent(16)},
			{Name: "getGreenComponent", Descriptor: "()I", Access: publicMethod, Body: midp.GraphicsColorComponent(8)},
			{Name: "getBlueComponent", Descriptor: "()I", Access: publicMethod, Body: midp.GraphicsColorComponent(0)},
			{Name: "drawImage", Descriptor: "(Lorg/kwis/msp/lcdui/Image;III)V", Access: publicMethod, Body: xorAware("drawImage", "(Ljavax/microedition/lcdui/Image;III)V", picturePasses, imageBounds)},
			// The blit with a source rectangle is MIDP's drawRegion with its
			// halves swapped and no transform; see drawImageRegion.
			{Name: "drawImage", Descriptor: "(Lorg/kwis/msp/lcdui/Image;IIIIIII)V", Access: publicMethod, Body: drawImageRegion},
			{Name: "getFont", Descriptor: "()Lorg/kwis/msp/lcdui/Font;", Access: publicNative},
			{Name: "setFont", Descriptor: "(Lorg/kwis/msp/lcdui/Font;)V", Access: publicMethod, Body: forwardSpecial(midp.GraphicsClass, "setFont", "(Ljavax/microedition/lcdui/Font;)V")},
			// setAlpha is a blend factor this platform keeps and reports, and
			// reset puts back the state a fresh Graphics would have had — both
			// are already the SKVM contracts of the same name, and reset here
			// also puts back the two states below, as KTF's does.
			{Name: "setAlpha", Descriptor: "(I)V", Access: publicNative},
			{Name: "getAlpha", Descriptor: "()I", Access: publicNative},
			{Name: "reset", Descriptor: "()V", Access: publicMethod, Body: resetGraphics},
			{Name: "getRGBPixels", Descriptor: "(IIII[III)V", Access: publicNative},
			{Name: "setRGBPixels", Descriptor: "(IIII[III)V", Access: publicNative},
			{Name: "drawChar", Descriptor: "(CIII)V", Access: publicMethod, Body: xorAware("drawChar", "(CIII)V", inkPasses, textBounds(measureChar, 1))},
			{Name: "clipRect", Descriptor: "(IIII)V", Access: publicNative},
			{Name: "drawArc", Descriptor: "(IIIIII)V", Access: publicMethod, Body: xorAware("drawArc", "(IIIIII)V", inkPasses, curveBounds)},
			{Name: "fillArc", Descriptor: "(IIIIII)V", Access: publicMethod, Body: xorAware("fillArc", "(IIIIII)V", inkPasses, curveBounds)},
			{Name: "drawRoundRect", Descriptor: "(IIIIII)V", Access: publicMethod, Body: xorAware("drawRoundRect", "(IIIIII)V", inkPasses, curveBounds)},
			{Name: "fillRoundRect", Descriptor: "(IIIIII)V", Access: publicMethod, Body: xorAware("fillRoundRect", "(IIIIII)V", inkPasses, curveBounds)},
			{Name: "fillRect", Descriptor: "(IIII)V", Access: publicMethod, Body: xorFillRect},
			{Name: "drawRect", Descriptor: "(IIII)V", Access: publicMethod, Body: xorAware("drawRect", "(IIII)V", inkPasses, rectBounds)},
			{Name: "drawLine", Descriptor: "(IIII)V", Access: publicMethod, Body: xorAware("drawLine", "(IIII)V", inkPasses, lineBounds)},
			{Name: "drawString", Descriptor: "(Ljava/lang/String;III)V", Access: publicMethod, Body: xorAware("drawString", "(Ljava/lang/String;III)V", inkPasses, textBounds(measureString, 1))},
			{Name: "drawSubstring", Descriptor: "(Ljava/lang/String;IIIII)V", Access: publicMethod, Body: xorAware("drawSubstring", "(Ljava/lang/String;IIIII)V", inkPasses, textBounds(measureSubstring, 3))},
			{Name: "drawChars", Descriptor: "([CIIIII)V", Access: publicMethod, Body: xorAware("drawChars", "([CIIIII)V", inkPasses, textBounds(measureChars, 3))},
			// What WIPI has and MIDP does not, composed from the calls above
			// in graphics.go. KTF answers each of them, and the comments there
			// say where this platform answers differently.
			//
			// **`getGrayScale` is deliberately absent.** KTF answers it with the
			// whole packed colour and the specification with the colour's grey
			// level, and nothing here settles which a title expects; a Jlet that
			// calls it is the evidence that would.
			//
			// **So are `getPixels` and `setPixels`.** Their byte form is the
			// handset's own — the specification ties it to the LCD — and the
			// two-byte RGB565 one KTF hands out is its 16-bit panel's, while
			// this platform's Display answers 24 bits a pixel. Which form an SKT
			// title reads is not settled; getRGBPixels and setRGBPixels move the
			// same rectangles as 0x00RRGGBB words.
			{Name: "setXORMode", Descriptor: "(Z)V", Access: publicMethod, Body: setXORMode},
			{Name: "isXORMode", Descriptor: "()Z", Access: publicMethod, Body: isXORMode},
			{Name: "setStrokeStyle", Descriptor: "(I)V", Access: publicMethod, Body: setStrokeStyle},
			{Name: "getStrokeStyle", Descriptor: "()I", Access: publicMethod, Body: getStrokeStyle},
			{Name: "getPixel", Descriptor: "(II)I", Access: publicMethod, Body: getPixel},
			{Name: "setPixel", Descriptor: "(II)V", Access: publicMethod, Body: setPixel},
			{Name: "copyArea", Descriptor: "(IIIIII)V", Access: publicMethod, Body: copyArea},
			{Name: "drawPolygon", Descriptor: "([I[I)V", Access: publicMethod, Body: drawPolygon},
		},
	}
}

// imageDefinition is the MIDP Image under a WIPI name. The factories are
// natives because they have to build an object carrying this class name, which
// is what a Card's own code will dispatch on.
func imageDefinition() jvm.ClassDefinition {
	return jvm.ClassDefinition{
		Name:      ImageClass,
		SuperName: midp.ImageClass,
		Access:    jvm.AccessPublic,
		Methods: []jvm.MethodDefinition{
			{Name: "createImage", Descriptor: "(II)Lorg/kwis/msp/lcdui/Image;", Access: publicStaticNat},
			{Name: "createImage", Descriptor: "(Ljava/lang/String;)Lorg/kwis/msp/lcdui/Image;", Access: publicStaticNat},
			{Name: "createImage", Descriptor: "([BII)Lorg/kwis/msp/lcdui/Image;", Access: publicStaticNat},
			{Name: "createImage", Descriptor: "(Lorg/kwis/msp/lcdui/Image;IIII)Lorg/kwis/msp/lcdui/Image;", Access: publicStaticNat},
			// The copy is a new image from createImage(int, int) with the
			// source drawn into it, rather than one the platform stamps; see
			// imageCopy for why it is mutable.
			{Name: "createImage", Descriptor: "(Lorg/kwis/msp/lcdui/Image;)Lorg/kwis/msp/lcdui/Image;", Access: publicStatic, Body: imageCopy},
			{Name: "getGraphics", Descriptor: "()Lorg/kwis/msp/lcdui/Graphics;", Access: publicNative},
		},
	}
}

func fontDefinition() jvm.ClassDefinition {
	return jvm.ClassDefinition{
		Name:      FontClass,
		SuperName: midp.FontClass,
		Access:    jvm.AccessPublic,
		Fields: []jvm.FieldDefinition{
			{Name: "FACE_SYSTEM", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(0)},
			{Name: "FACE_MONOSPACE", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(32)},
			{Name: "FACE_PROPORTIONAL", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(64)},
			{Name: "STYLE_PLAIN", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(0)},
			{Name: "STYLE_BOLD", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(1)},
			{Name: "STYLE_ITALIC", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(2)},
			{Name: "STYLE_UNDERLINED", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(4)},
			{Name: "SIZE_SMALL", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(8)},
			{Name: "SIZE_MEDIUM", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(0)},
			{Name: "SIZE_LARGE", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(16)},
		},
		Methods: []jvm.MethodDefinition{
			{Name: "getDefaultFont", Descriptor: "()Lorg/kwis/msp/lcdui/Font;", Access: publicStaticNat},
			{Name: "getFont", Descriptor: "(III)Lorg/kwis/msp/lcdui/Font;", Access: publicStaticNat},
		},
	}
}

func backLightDefinition() jvm.ClassDefinition {
	return jvm.ClassDefinition{
		Name:      BackLightClass,
		SuperName: "java/lang/Object",
		Access:    jvm.AccessPublic | jvm.AccessFinal,
		Methods: []jvm.MethodDefinition{
			// There is no lamp to drive, which is the decision `docs/history/skt.md`
			// records for the SKVM class of the same purpose.
			{Name: "alwaysOn", Descriptor: "()V", Access: publicStatic, Body: doNothing},
			{Name: "on", Descriptor: "(III)V", Access: publicStatic, Body: doNothing},
			{Name: "off", Descriptor: "()V", Access: publicStatic, Body: doNothing},
			{Name: "before", Descriptor: "()V", Access: publicStatic, Body: doNothing},
		},
	}
}

// fileDefinition and fileSystemDefinition are WIPI's own filesystem. They go
// through the same Host save boundary the SKVM `XFile` and MIDP RMS use, so a
// title persists into the one owner directory whichever vocabulary it writes
// with.
func fileDefinition() jvm.ClassDefinition {
	return jvm.ClassDefinition{
		Name:      FileClass,
		SuperName: "java/lang/Object",
		Access:    jvm.AccessPublic,
		Fields: []jvm.FieldDefinition{
			// The specification's open modes: WRITE appends, WRITE_TRUNC
			// empties the file on open.
			{Name: "READ_ONLY", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(1)},
			{Name: "WRITE", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(2)},
			{Name: "WRITE_TRUNC", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(3)},
			{Name: "READ_WRITE", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(4)},
		},
		Methods: []jvm.MethodDefinition{
			{Name: "<init>", Descriptor: "(Ljava/lang/String;I)V", Access: publicNative},
			{Name: "<init>", Descriptor: "(Ljava/lang/String;II)V", Access: publicNative},
			{Name: "read", Descriptor: "([B)I", Access: publicNative},
			{Name: "read", Descriptor: "([BII)I", Access: publicNative},
			{Name: "write", Descriptor: "([B)I", Access: publicNative},
			{Name: "write", Descriptor: "([BII)I", Access: publicNative},
			{Name: "write", Descriptor: "(I)I", Access: publicNative, Throws: []string{jvm.IOExceptionClass}},
			{Name: "seek", Descriptor: "(I)V", Access: publicNative},
			{Name: "tell", Descriptor: "()I", Access: publicNative},
			{Name: "sizeOf", Descriptor: "()I", Access: publicNative},
			{Name: "close", Descriptor: "()V", Access: publicNative},
			{Name: "openInputStream", Descriptor: "()Ljava/io/InputStream;", Access: publicNative},
			{Name: "openDataInputStream", Descriptor: "()Ljava/io/DataInputStream;", Access: publicNative},
			{Name: "openOutputStream", Descriptor: "()Ljava/io/OutputStream;", Access: publicNative},
			{Name: "openDataOutputStream", Descriptor: "()Ljava/io/DataOutputStream;", Access: publicNative},
		},
	}
}

// The access flags a path is named under, and the longest name. The
// specification gives the flags these numbers and leaves the length to the
// handset; 255 bytes is the length the WIPI storage contract
// (docs/wipi-storage.md) sets on every platform here.
const (
	PrivateAccess     int32 = 1
	SharedAccess      int32 = 2
	SystemAccess      int32 = 3
	MaxFilenameLength int32 = 255
)

// fileSystemDefinition is the static half of WIPI's filesystem. Every member
// that names a path comes twice, once with the access flag that picks the
// private, shared or system directory and once without it, meaning the
// private one. A title has only the one directory here, so the platform
// answers both forms alike, as docs/wipi-storage.md has every platform do.
func fileSystemDefinition() jvm.ClassDefinition {
	const text = "Ljava/lang/String;"
	io := []string{jvm.IOExceptionClass}
	guarded := []string{jvm.IOExceptionClass, "java/lang/SecurityException"}
	return jvm.ClassDefinition{
		Name:      FileSystemClass,
		SuperName: "java/lang/Object",
		Access:    jvm.AccessPublic | jvm.AccessFinal,
		Fields: []jvm.FieldDefinition{
			{Name: "PRIVATE_ACCESS", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(PrivateAccess)},
			{Name: "SHARED_ACCESS", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(SharedAccess)},
			{Name: "SYSTEM_ACCESS", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(SystemAccess)},
			{Name: "MAX_FILENAME_LENGTH", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(MaxFilenameLength)},
		},
		Methods: []jvm.MethodDefinition{
			{Name: "<init>", Descriptor: "()V", Access: publicMethod, Body: superInit("java/lang/Object", "()V")},
			{Name: "available", Descriptor: "()I", Access: publicStaticNat},
			{Name: "totalSpace", Descriptor: "()I", Access: publicStaticNat},
			{Name: "getMaxFilenameLength", Descriptor: "()I", Access: publicStatic, Body: answerInt(MaxFilenameLength)},
			{Name: "toCString", Descriptor: "(" + text + ")[B", Access: publicStaticNat},
			{Name: "exists", Descriptor: "(" + text + ")Z", Access: publicStaticNat, Throws: io},
			{Name: "exists", Descriptor: "(" + text + "I)Z", Access: publicStaticNat, Throws: guarded},
			{Name: "isFile", Descriptor: "(" + text + ")Z", Access: publicStaticNat, Throws: io},
			{Name: "isFile", Descriptor: "(" + text + "I)Z", Access: publicStaticNat, Throws: guarded},
			{Name: "isDirectory", Descriptor: "(" + text + ")Z", Access: publicStaticNat, Throws: io},
			{Name: "isDirectory", Descriptor: "(" + text + "I)Z", Access: publicStaticNat, Throws: guarded},
			{Name: "getCreationTime", Descriptor: "(" + text + ")I", Access: publicStaticNat, Throws: io},
			{Name: "getCreationTime", Descriptor: "(" + text + "I)I", Access: publicStaticNat, Throws: guarded},
			{Name: "list", Descriptor: "(" + text + ")Ljava/util/Vector;", Access: publicStaticNat, Throws: io},
			{Name: "list", Descriptor: "(" + text + "I)Ljava/util/Vector;", Access: publicStaticNat, Throws: guarded},
			{Name: "mkdir", Descriptor: "(" + text + ")V", Access: publicStaticNat, Throws: io},
			{Name: "mkdir", Descriptor: "(" + text + "I)V", Access: publicStaticNat, Throws: guarded},
			{Name: "rmdir", Descriptor: "(" + text + ")V", Access: publicStaticNat, Throws: io},
			{Name: "rmdir", Descriptor: "(" + text + "I)V", Access: publicStaticNat, Throws: guarded},
			{Name: "remove", Descriptor: "(" + text + ")V", Access: publicStaticNat, Throws: io},
			{Name: "remove", Descriptor: "(" + text + "I)V", Access: publicStaticNat, Throws: guarded},
			{Name: "rename", Descriptor: "(" + text + text + ")V", Access: publicStaticNat, Throws: io},
			{Name: "rename", Descriptor: "(" + text + text + "I)V", Access: publicStaticNat, Throws: guarded},
			{Name: "sizeOf", Descriptor: "(" + text + ")I", Access: publicStaticNat},
		},
	}
}

// clipDefinition and its two companions are WIPI's sound. A Clip holds the
// bytes and a name for the format; the Player starts and stops one. Both go
// through the platform's own audio path, which is where the formats this
// project decodes are decided (`docs/audio.md`).
func clipDefinition() jvm.ClassDefinition {
	return jvm.ClassDefinition{
		Name:      ClipClass,
		SuperName: "java/lang/Object",
		Access:    jvm.AccessPublic,
		Methods: []jvm.MethodDefinition{
			{Name: "<init>", Descriptor: "(Ljava/lang/String;[B)V", Access: publicNative},
			{Name: "<init>", Descriptor: "(Ljava/lang/String;Ljava/lang/String;)V", Access: publicNative},
			{Name: "setListener", Descriptor: "(Lorg/kwis/msp/media/PlayListener;)V", Access: publicNative},
			{Name: "setVolume", Descriptor: "(I)V", Access: publicNative},
			{Name: "setVolume", Descriptor: "(I)Z", Access: publicNative},
			{Name: "getVolume", Descriptor: "()I", Access: publicNative},
			{Name: "getType", Descriptor: "()Ljava/lang/String;", Access: publicNative},
		},
	}
}

func playListenerDefinition() jvm.ClassDefinition {
	return jvm.ClassDefinition{
		Name:      PlayListenerClass,
		SuperName: "java/lang/Object",
		Access:    jvm.AccessPublic | jvm.AccessInterface | jvm.AccessAbstract,
		Fields: []jvm.FieldDefinition{
			{Name: "ERROR", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(PlayEventError)},
			{Name: "END_OF_DATA", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(PlayEventEndOfData)},
			{Name: "START", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(PlayEventStart)},
			{Name: "STOP", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(PlayEventStop)},
			{Name: "PAUSE", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(PlayEventPause)},
			{Name: "RESUME", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(PlayEventResume)},
			{Name: "RECORD", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(PlayEventRecord)},
			{Name: "FULL_OF_DATA", Descriptor: "I", Access: constantField, Constant: jvm.IntValue(PlayEventFullOfData)},
		},
		Methods: []jvm.MethodDefinition{
			{Name: "playUpdate", Descriptor: "(Lorg/kwis/msp/media/Clip;II)V", Access: jvm.AccessPublic | jvm.AccessAbstract},
		},
	}
}

func playerDefinition() jvm.ClassDefinition {
	return jvm.ClassDefinition{
		Name:      PlayerClass,
		SuperName: "java/lang/Object",
		Access:    jvm.AccessPublic | jvm.AccessFinal,
		Methods: []jvm.MethodDefinition{
			{Name: "play", Descriptor: "(Lorg/kwis/msp/media/Clip;Z)Z", Access: publicStaticNat},
			{Name: "stop", Descriptor: "(Lorg/kwis/msp/media/Clip;)Z", Access: publicStaticNat},
			{Name: "pause", Descriptor: "(Lorg/kwis/msp/media/Clip;)Z", Access: publicStaticNat},
			{Name: "resume", Descriptor: "(Lorg/kwis/msp/media/Clip;)Z", Access: publicStaticNat},
		},
	}
}

// vibratorDefinition serves `Vibrator.on(level, duration)` and `Vibrator.off()`.
//
// `level` is a percentage from 0 to 100 where zero is off, `duration` is
// milliseconds, and a duration of zero with a level above zero means until the
// guest stops it — the rules the vibrator holds. `off()` is not in the
// specification, whose way to stop is `on(0, ...)`, but the guests call it, so
// it is served and records the same request.
//
// These bodies used to do nothing, on the reasoning that there is no hardware
// to drive. Whether there is any is the Host's answer rather than a class
// library's: a browser has `navigator.vibrate`. A nil vibrator restores the
// old behavior exactly, which is what a caller that has no state to record
// into gets.
func vibratorDefinition(vibrator *backend.Vibrator) jvm.ClassDefinition {
	on := doNothing
	off := doNothing
	if vibrator != nil {
		on = func(_ *jvm.Invocation, arguments []jvm.Value) (jvm.Value, error) {
			if len(arguments) < 2 {
				return jvm.VoidValue(), fmt.Errorf("Vibrator.on expected a level and a duration, got %d", len(arguments))
			}
			level, err := arguments[0].Int32()
			if err != nil {
				return jvm.VoidValue(), err
			}
			duration, err := arguments[1].Int32()
			if err != nil {
				return jvm.VoidValue(), err
			}
			vibrator.Vibrate(int(level), int(duration))
			return jvm.VoidValue(), nil
		}
		off = func(*jvm.Invocation, []jvm.Value) (jvm.Value, error) {
			vibrator.Stop()
			return jvm.VoidValue(), nil
		}
	}
	return jvm.ClassDefinition{
		Name:      VibratorClass,
		SuperName: "java/lang/Object",
		Access:    jvm.AccessPublic | jvm.AccessFinal,
		Methods: []jvm.MethodDefinition{
			{Name: "on", Descriptor: "(II)V", Access: publicStatic, Body: on},
			{Name: "off", Descriptor: "()V", Access: publicStatic, Body: off},
		},
	}
}

// networkDefinition, socketDefinition and urlDefinition are WIPI's radio, and
// nothing behind them connects. `docs/network.md` carries the reason this
// project answers no network on any platform: reporting a connection a title
// can never read from is worse than reporting none. The classes exist so a
// title that names one resolves it and reaches its own error path.
func networkDefinition() jvm.ClassDefinition {
	return jvm.ClassDefinition{
		Name:      NetworkClass,
		SuperName: "java/lang/Object",
		Access:    jvm.AccessPublic | jvm.AccessFinal,
		Methods: []jvm.MethodDefinition{
			{Name: "connect", Descriptor: "()I", Access: publicStatic, Body: answerInt(-1)},
			{Name: "disconnect", Descriptor: "()V", Access: publicStatic, Body: doNothing},
			{Name: "isConnected", Descriptor: "()Z", Access: publicStatic, Body: answerBool(false)},
		},
	}
}

func socketDefinition() jvm.ClassDefinition {
	return jvm.ClassDefinition{
		Name:      SocketClass,
		SuperName: "java/lang/Object",
		Access:    jvm.AccessPublic,
		Methods: []jvm.MethodDefinition{
			{Name: "close", Descriptor: "()V", Access: publicMethod, Body: doNothing},
			{Name: "getInputStream", Descriptor: "()Ljava/io/InputStream;", Access: publicMethod, Body: refuseConnection},
			{Name: "getOutputStream", Descriptor: "()Ljava/io/OutputStream;", Access: publicMethod, Body: refuseConnection},
		},
	}
}

func urlDefinition() jvm.ClassDefinition {
	return jvm.ClassDefinition{
		Name:      URLClass,
		SuperName: "java/lang/Object",
		Access:    jvm.AccessPublic | jvm.AccessFinal,
		Methods: []jvm.MethodDefinition{
			{Name: "find", Descriptor: "(Ljava/lang/String;)Lorg/kwis/msf/io/Socket;", Access: publicStatic, Body: refuseConnection},
		},
	}
}

func refuseConnection(*jvm.Invocation, []jvm.Value) (jvm.Value, error) {
	return jvm.VoidValue(), jvm.Throw("java/io/IOException", "this runtime has no network")
}
