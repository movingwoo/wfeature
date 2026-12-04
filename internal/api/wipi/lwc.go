package wipi

import "github.com/movingwoo/wfeature/internal/jvm"

const (
	componentClass          = "org/kwis/msp/lwc/Component"
	containerComponentClass = "org/kwis/msp/lwc/ContainerComponent"
	shellComponentClass     = "org/kwis/msp/lwc/ShellComponent"
	annunciatorClass        = "org/kwis/msp/lwc/AnnunciatorComponent"
)

func annunciatorDefinition() jvm.ClassDefinition {
	return jvm.ClassDefinition{
		Name: annunciatorClass, SuperName: shellComponentClass, Access: publicMethod,
		Methods: []jvm.MethodDefinition{
			{Name: "<init>", Descriptor: "(Z)V", Access: publicMethod, Body: func(_ *jvm.Invocation, args []jvm.Value) (jvm.Value, error) {
				object, err := receiver(args)
				if err == nil {
					object.SetFieldValue("host:annunciator-transparent", args[1])
				}
				return jvm.VoidValue(), err
			}},
			{Name: "show", Descriptor: "()V", Access: publicMethod, Body: func(_ *jvm.Invocation, args []jvm.Value) (jvm.Value, error) {
				object, err := receiver(args)
				if err == nil {
					object.SetFieldValue("host:annunciator-shown", jvm.IntValue(1))
				}
				return jvm.VoidValue(), err
			}},
			{Name: "isShown", Descriptor: "()Z", Access: publicMethod, Body: func(_ *jvm.Invocation, args []jvm.Value) (jvm.Value, error) {
				object, err := receiver(args)
				if err != nil {
					return jvm.VoidValue(), err
				}
				if value, ok := object.FieldValue("host:annunciator-shown"); ok {
					return value, nil
				}
				return jvm.IntValue(0), nil
			}},
			{Name: "hide", Descriptor: "()V", Access: publicMethod, Body: func(*jvm.Invocation, []jvm.Value) (jvm.Value, error) {
				return jvm.VoidValue(), jvm.Throw("java/lang/IllegalStateException", "the handset annunciator cannot be hidden")
			}},
		},
	}
}
