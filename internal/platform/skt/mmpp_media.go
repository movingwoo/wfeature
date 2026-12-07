package skt

import (
	"strconv"
	"strings"

	"github.com/movingwoo/wfeature/internal/api/midp"
	"github.com/movingwoo/wfeature/internal/jvm"
)

const mmppPlayerClass = "mmpp/media/MediaPlayer"
const mmppPlayerDescriptor = "L" + midp.PlayerClass + ";"

// EZ-Java keeps the sound source and settings across stop/start. Stopping
// or replacing a sound releases its MMAPI handle.
func (runtime *Runtime) defineMMPPMedia() error {
	const method = jvm.AccessPublic | jvm.AccessSynchronized
	if err := runtime.VM.DefineClass(jvm.ClassDefinition{
		Name: mmppPlayerClass, SuperName: jvm.ObjectClass, Access: jvm.AccessPublic,
		Fields: []jvm.FieldDefinition{
			{Name: "source", Descriptor: "[B", Access: jvm.AccessPrivate},
			{Name: "location", Descriptor: "Ljava/lang/String;", Access: jvm.AccessPrivate},
			{Name: "loop", Descriptor: "Z", Access: jvm.AccessPrivate},
			{Name: "volume", Descriptor: "I", Access: jvm.AccessPrivate},
			{Name: "player", Descriptor: mmppPlayerDescriptor, Access: jvm.AccessPrivate},
		},
		Methods: []jvm.MethodDefinition{
			{Name: "<init>", Descriptor: "()V", Access: jvm.AccessPublic, Body: func(call *jvm.Invocation, args []jvm.Value) (jvm.Value, error) {
				owner, err := referenceArgument(args, 0)
				if err != nil {
					return jvm.VoidValue(), err
				}
				return jvm.VoidValue(), call.VM().SetField(owner, mmppPlayerClass, "volume", "I", jvm.IntValue(100))
			}},
			{Name: "setMediaSource", Descriptor: "([B)V", Access: method, Body: runtime.mmppSetSource},
			{Name: "setMediaLocation", Descriptor: "(Ljava/lang/String;)V", Access: method, Body: runtime.mmppSetLocation},
			{Name: "setPlayBackLoop", Descriptor: "(Z)V", Access: method, Body: func(call *jvm.Invocation, args []jvm.Value) (jvm.Value, error) {
				owner, err := referenceArgument(args, 0)
				if err != nil {
					return jvm.VoidValue(), err
				}
				return jvm.VoidValue(), call.VM().SetField(owner, mmppPlayerClass, "loop", "Z", args[1])
			}},
			{Name: "setVolumeLevel", Descriptor: "(Ljava/lang/String;)V", Access: method, Body: runtime.mmppSetVolume},
			{Name: "getVolumeLevel", Descriptor: "()Ljava/lang/String;", Access: method, Body: mmppGetVolume},
			{Name: "start", Descriptor: "()V", Access: method, Body: runtime.mmppStart},
			{Name: "stop", Descriptor: "()V", Access: method, Body: runtime.mmppStop},
		},
	}); err != nil {
		return err
	}
	return runtime.VM.DefineClass(jvm.ClassDefinition{
		Name: "mmpp/media/Vibration", SuperName: jvm.ObjectClass, Access: jvm.AccessPublic,
		Methods: []jvm.MethodDefinition{{Name: "start", Descriptor: "(II)V", Access: jvm.AccessPublic | jvm.AccessStatic,
			Body: func(call *jvm.Invocation, args []jvm.Value) (jvm.Value, error) {
				return runtime.vibrationStart(call.VM(), args)
			}}},
	})
}

func mmppReferenceField(call *jvm.Invocation, owner *jvm.Object, name, descriptor string) (*jvm.Object, error) {
	value, err := call.VM().Field(owner, mmppPlayerClass, name, descriptor)
	if err != nil {
		return nil, err
	}
	return value.Reference()
}

func (runtime *Runtime) mmppStop(call *jvm.Invocation, args []jvm.Value) (jvm.Value, error) {
	owner, err := referenceArgument(args, 0)
	if err != nil {
		return jvm.VoidValue(), err
	}
	player, err := mmppReferenceField(call, owner, "player", mmppPlayerDescriptor)
	if err != nil || player == nil {
		return jvm.VoidValue(), err
	}
	if _, err := call.InvokeVirtual(player, "close", "()V"); err != nil {
		return jvm.VoidValue(), err
	}
	return jvm.VoidValue(), call.VM().SetField(owner, mmppPlayerClass, "player", mmppPlayerDescriptor, jvm.ReferenceValue(nil))
}

func (runtime *Runtime) mmppSetSource(call *jvm.Invocation, args []jvm.Value) (jvm.Value, error) {
	source, err := referenceArgument(args, 1)
	if err != nil {
		return jvm.VoidValue(), err
	}
	if source == nil {
		return jvm.VoidValue(), newGuestException("java/lang/NullPointerException", "media source is null")
	}
	array, ok := source.Native.(*jvm.Array)
	if !ok || array.Component.Kind != jvm.TypeByte || array.Length() > maxMediaBytes {
		return jvm.VoidValue(), newGuestException("java/lang/IllegalArgumentException", "invalid media source")
	}
	if _, err := runtime.mmppStop(call, args); err != nil {
		return jvm.VoidValue(), err
	}
	owner, _ := args[0].Reference()
	if err := call.VM().SetField(owner, mmppPlayerClass, "location", "Ljava/lang/String;", jvm.ReferenceValue(nil)); err != nil {
		return jvm.VoidValue(), err
	}
	return jvm.VoidValue(), call.VM().SetField(owner, mmppPlayerClass, "source", "[B", args[1])
}

func (runtime *Runtime) mmppSetLocation(call *jvm.Invocation, args []jvm.Value) (jvm.Value, error) {
	location, err := stringArgument(args, 1)
	if err != nil {
		return jvm.VoidValue(), err
	}
	if _, err := runtime.mmppResource(location); err != nil {
		return jvm.VoidValue(), err
	}
	if _, err := runtime.mmppStop(call, args); err != nil {
		return jvm.VoidValue(), err
	}
	owner, _ := args[0].Reference()
	if err := call.VM().SetField(owner, mmppPlayerClass, "source", "[B", jvm.ReferenceValue(nil)); err != nil {
		return jvm.VoidValue(), err
	}
	return jvm.VoidValue(), call.VM().SetField(owner, mmppPlayerClass, "location", "Ljava/lang/String;", args[1])
}

func (runtime *Runtime) mmppResource(location string) ([]byte, error) {
	data, ok := runtime.Archive.Resource(strings.TrimPrefix(location, "/"))
	if !ok || len(data) > maxMediaBytes {
		return nil, newGuestException("java/io/IOException", "invalid packaged media resource")
	}
	return data, nil
}

func mmppGetVolume(call *jvm.Invocation, args []jvm.Value) (jvm.Value, error) {
	owner, err := referenceArgument(args, 0)
	if err != nil {
		return jvm.VoidValue(), err
	}
	volume, err := call.VM().Field(owner, mmppPlayerClass, "volume", "I")
	if err != nil {
		return jvm.VoidValue(), err
	}
	n, err := volume.Int32()
	if err != nil {
		return jvm.VoidValue(), err
	}
	return jvm.ReferenceValue(call.VM().NewString(strconv.Itoa(int(n / 20)))), nil
}

func (runtime *Runtime) mmppSetVolume(call *jvm.Invocation, args []jvm.Value) (jvm.Value, error) {
	level, err := stringArgument(args, 1)
	if err != nil {
		return jvm.VoidValue(), err
	}
	n, err := strconv.ParseInt(level, 10, 32)
	if err != nil || n < 0 || n > 5 {
		return jvm.VoidValue(), newGuestException("java/lang/IllegalArgumentException", "volume level must be 0 to 5")
	}
	owner, err := referenceArgument(args, 0)
	if err != nil {
		return jvm.VoidValue(), err
	}
	volume := jvm.IntValue(int32(n) * 20)
	player, err := mmppReferenceField(call, owner, "player", mmppPlayerDescriptor)
	if err != nil {
		return jvm.VoidValue(), err
	}
	if player != nil {
		if err := mmppPlayerVolume(call, player, volume); err != nil {
			return jvm.VoidValue(), err
		}
	}
	return jvm.VoidValue(), call.VM().SetField(owner, mmppPlayerClass, "volume", "I", volume)
}

func mmppPlayerVolume(call *jvm.Invocation, player *jvm.Object, volume jvm.Value) error {
	control, err := call.InvokeVirtual(player, "getControl", "(Ljava/lang/String;)Ljavax/microedition/media/Control;",
		jvm.ReferenceValue(call.VM().NewString("VolumeControl")))
	if err != nil {
		return err
	}
	ref, err := control.Reference()
	if err != nil {
		return err
	}
	_, err = call.InvokeVirtual(ref, "setLevel", "(I)I", volume)
	return err
}

func (runtime *Runtime) mmppStart(call *jvm.Invocation, args []jvm.Value) (jvm.Value, error) {
	owner, err := referenceArgument(args, 0)
	if err != nil {
		return jvm.VoidValue(), err
	}
	player, err := mmppReferenceField(call, owner, "player", mmppPlayerDescriptor)
	if err != nil {
		return jvm.VoidValue(), err
	}
	if player != nil {
		state, err := call.InvokeVirtual(player, "getState", "()I")
		if err != nil {
			return jvm.VoidValue(), err
		}
		if current, _ := state.Int32(); current == playerStarted {
			return jvm.VoidValue(), nil
		}
		return jvm.VoidValue(), mmppStartPlayer(call, owner, player)
	}
	source, err := mmppReferenceField(call, owner, "source", "[B")
	if err != nil {
		return jvm.VoidValue(), err
	}
	var data []byte
	if source != nil {
		data, err = jvm.ByteArraySnapshot(source)
	} else {
		location, fieldErr := mmppReferenceField(call, owner, "location", "Ljava/lang/String;")
		if fieldErr != nil {
			return jvm.VoidValue(), fieldErr
		}
		name, ok := jvm.StringText(location)
		if !ok {
			return jvm.VoidValue(), newGuestException("java/lang/IllegalStateException", "media source is unset")
		}
		data, err = runtime.mmppResource(name)
	}
	if err != nil {
		return jvm.VoidValue(), err
	}
	value, err := runtime.newPlayer(call.VM(), data, "application/vnd.smaf")
	if err != nil {
		return jvm.VoidValue(), err
	}
	player, _ = value.Reference()
	if err := mmppStartPlayer(call, owner, player); err != nil {
		_, _ = call.InvokeVirtual(player, "close", "()V")
		return jvm.VoidValue(), err
	}
	return jvm.VoidValue(), call.VM().SetField(owner, mmppPlayerClass, "player", mmppPlayerDescriptor, value)
}

func mmppStartPlayer(call *jvm.Invocation, owner, player *jvm.Object) error {
	loop, err := call.VM().Field(owner, mmppPlayerClass, "loop", "Z")
	if err != nil {
		return err
	}
	count := int32(1)
	if enabled, _ := loop.Int32(); enabled != 0 {
		count = -1
	}
	if _, err := call.InvokeVirtual(player, "setLoopCount", "(I)V", jvm.IntValue(count)); err != nil {
		return err
	}
	if _, err := call.InvokeVirtual(player, "realize", "()V"); err != nil {
		return err
	}
	volume, err := call.VM().Field(owner, mmppPlayerClass, "volume", "I")
	if err != nil {
		return err
	}
	if err := mmppPlayerVolume(call, player, volume); err != nil {
		return err
	}
	_, err = call.InvokeVirtual(player, "start", "()V")
	return err
}
