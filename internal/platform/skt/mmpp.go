package skt

import (
	"math"
	"strconv"
	"strings"

	"github.com/movingwoo/wfeature/internal/api/midp"
	"github.com/movingwoo/wfeature/internal/jvm"
)

const (
	mmppGraphicsClass = "mmpp/microedition/lcdui/GraphicsX"
	mmppAlphaField    = "host:mmpp-alpha"
	mmppOpaque        = 256
	mmppFractionBits  = 12
	mmppFixedOne      = 1 << mmppFractionBits
	mmppFixedMax      = (math.MaxInt32 >> mmppFractionBits) * mmppFixedOne
)

func (runtime *Runtime) defineMMPP() error {
	const publicStatic = jvm.AccessPublic | jvm.AccessStatic
	if err := runtime.defineMMPPMedia(); err != nil {
		return err
	}
	if err := runtime.VM.DefineClass(jvm.ClassDefinition{
		Name: "mmpp/lang/MathFP", SuperName: jvm.ObjectClass, Access: jvm.AccessPublic,
		Methods: []jvm.MethodDefinition{
			{Name: "parseFP", Descriptor: "(I)I", Access: publicStatic, Body: mmppFixedInt},
			{Name: "parseFP", Descriptor: "(Ljava/lang/String;)I", Access: publicStatic, Body: mmppFixedString},
			{Name: "multiply", Descriptor: "(II)I", Access: publicStatic, Body: mmppFixedMultiply},
			{Name: "add", Descriptor: "(II)I", Access: publicStatic, Body: func(_ *jvm.Invocation, args []jvm.Value) (jvm.Value, error) {
				x, y, err := pointArguments(args, 0)
				return jvm.IntValue(x + y), err
			}},
			{Name: "toInt", Descriptor: "(I)I", Access: publicStatic, Body: func(_ *jvm.Invocation, args []jvm.Value) (jvm.Value, error) {
				x, err := intArgument(args, 0)
				return jvm.IntValue((x + mmppFixedOne/2) >> mmppFractionBits), err
			}},
		},
	}); err != nil {
		return err
	}
	if err := runtime.VM.DefineClass(jvm.ClassDefinition{
		Name: "mmpp/phone/Phone", SuperName: jvm.ObjectClass, Access: jvm.AccessPublic,
		Methods: []jvm.MethodDefinition{{Name: "getProperty", Descriptor: "(Ljava/lang/String;)Ljava/lang/String;", Access: publicStatic, Body: runtime.mmppPhoneProperty}},
	}); err != nil {
		return err
	}
	return runtime.VM.DefineClass(jvm.ClassDefinition{
		Name: mmppGraphicsClass, SuperName: midp.GraphicsClass, Access: jvm.AccessPublic,
		Fields:  []jvm.FieldDefinition{{Name: "DEFAULT_ALPHA", Descriptor: "I", Access: publicStatic, Constant: jvm.IntValue(mmppOpaque)}},
		Methods: []jvm.MethodDefinition{{Name: "setAlpha", Descriptor: "(I)V", Access: jvm.AccessPublic, Body: mmppSetAlpha}},
	})
}

func (runtime *Runtime) mmppPhoneProperty(call *jvm.Invocation, args []jvm.Value) (jvm.Value, error) {
	key, err := stringArgument(args, 0)
	if err != nil || key != "MIN" {
		return jvm.ReferenceValue(nil), err
	}
	return jvm.ReferenceValue(call.VM().NewString(runtime.subscriberNumber)), nil
}

// MMPP represents one as 4096 in a signed 32-bit word. Products keep their
// low fractional bits until the two factors have been multiplied.
func mmppFixedInt(_ *jvm.Invocation, args []jvm.Value) (jvm.Value, error) {
	i, err := intArgument(args, 0)
	if err != nil {
		return jvm.VoidValue(), err
	}
	if i < math.MinInt32/mmppFixedOne || i > math.MaxInt32/mmppFixedOne {
		return jvm.VoidValue(), newGuestException("java/lang/NumberFormatException", "fixed-point integer out of range")
	}
	return jvm.IntValue(i * mmppFixedOne), nil
}

func mmppFixedString(_ *jvm.Invocation, args []jvm.Value) (jvm.Value, error) {
	s, err := stringArgument(args, 0)
	if err != nil {
		return jvm.VoidValue(), err
	}
	number, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	scaled := math.Trunc(number * mmppFixedOne)
	if err != nil || math.IsNaN(scaled) || scaled < math.MinInt32 || scaled > mmppFixedMax {
		return jvm.VoidValue(), newGuestException("java/lang/NumberFormatException", "invalid fixed-point number")
	}
	return jvm.IntValue(int32(scaled)), nil
}

func mmppFixedMultiply(_ *jvm.Invocation, args []jvm.Value) (jvm.Value, error) {
	x, y, err := pointArguments(args, 0)
	if err != nil {
		return jvm.VoidValue(), err
	}
	product := int64(x) * int64(y) >> mmppFractionBits
	if product < math.MinInt32 || product > mmppFixedMax {
		return jvm.VoidValue(), newGuestException("java/lang/ArithmeticException", "fixed-point multiplication overflow")
	}
	return jvm.IntValue(int32(product)), nil
}

func mmppSetAlpha(_ *jvm.Invocation, args []jvm.Value) (jvm.Value, error) {
	g, err := referenceArgument(args, 0)
	if err != nil {
		return jvm.VoidValue(), err
	}
	alpha, err := intArgument(args, 1)
	if err != nil {
		return jvm.VoidValue(), err
	}
	if alpha < 0 || alpha > mmppOpaque {
		return jvm.VoidValue(), newGuestException("java/lang/IllegalArgumentException", "alpha must be 0 to 256")
	}
	g.SetFieldValue(mmppAlphaField, jvm.IntValue(alpha))
	return jvm.VoidValue(), nil
}

// Both the top 8-bit alpha and DEFAULT_ALPHA paint at full opacity. The
// blend factor travels with the guest Graphics through a checkpoint.
func mmppAlpha(args []jvm.Value) int {
	g, _ := args[0].Reference()
	if g.ClassName == mmppGraphicsClass {
		if v, ok := g.FieldValue(mmppAlphaField); ok {
			if a, err := v.Int32(); err == nil && a >= 0 && a < 255 {
				return int(a)
			}
		}
	}
	return mmppOpaque
}

func (context *graphicsContext) fillMMPPRect(rect paintRect, alpha int) {
	r, g, b := context.colorBytes()
	keep := mmppOpaque - alpha
	for y := rect.minY; y < rect.maxY; y++ {
		for x := rect.minX; x < rect.maxX; x++ {
			i := (y*context.width + x) * 4
			dst := context.pixels[i : i+4]
			dst[0] = byte((alpha*int(r) + keep*int(dst[0])) >> 8)
			dst[1] = byte((alpha*int(g) + keep*int(dst[1])) >> 8)
			dst[2] = byte((alpha*int(b) + keep*int(dst[2])) >> 8)
			dst[3] = 255
		}
	}
}
