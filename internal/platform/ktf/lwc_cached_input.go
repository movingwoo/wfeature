package ktf

import (
	"github.com/movingwoo/wfeature/internal/jvm"
)

// Both revisions keep two TextFieldComponents focused across unrelated screens.
// Their key handler copies the active component string into a String[] which the
// card paints. Its scene, form page and active index also own the edit.
type cachedTextLayout struct {
	scene, pages, selected, displayed, fields uint32
}

var cachedTextLayouts = map[string]cachedTextLayout{
	"e71aa784e89a16514b4084c76fd3690d9ce56cab759c50f3a6dbdcf307ed4101": {0x264, 0x2f8, 0x430, 0x460, 0x6d4},
	"f6563b50af116bba0544579667b6e9fcdcc9e1d42dff3b0d38660d4b3d95d84f": {0x274, 0x308, 0x43c, 0x46c, 0x6c0},
}

type cachedTextCell struct {
	array *jvm.Array
	index int
	value jvm.Value
}

func (client *Client) cardCachedText(field *jvm.Object) (cachedTextCell, bool) {
	var cell cachedTextCell
	layout, ok := cachedTextLayouts[client.revision.Digest()]
	card := client.runtime.topCard()
	cardAddress, bound := client.vm.AOTAddress(card)
	fieldAddress, fieldBound := client.vm.AOTAddress(field)
	if !ok || !bound || !fieldBound || card.ClassName != "b" {
		return cell, false
	}
	base := cardAddress + javaInstanceSize + javaInstanceHeader
	word := client.runtime.ReadWord
	scene, err := word(base + layout.scene)
	if err != nil || scene != 305 {
		return cell, false
	}
	pages := client.cardArray(base, layout.pages, "[I")
	if pages == nil {
		return cell, false
	}
	page, err := pages.Load(2)
	if err != nil || page != jvm.IntValue(1) {
		return cell, false
	}
	index, err := word(base + layout.selected)
	if err != nil || index > 1 {
		return cell, false
	}
	owner, err := word(base + layout.fields + index*4)
	if err != nil || owner != fieldAddress {
		return cell, false
	}
	array := client.cardArray(base, layout.displayed, "[Ljava/lang/String;")
	if array == nil {
		return cell, false
	}
	value, err := array.Load(int(index))
	return cachedTextCell{array, int(index), value}, err == nil
}

func (client *Client) cardArray(base, offset uint32, class string) *jvm.Array {
	address, err := client.runtime.ReadWord(base + offset)
	object, ok := client.vm.AOTObjectAt(address)
	if err != nil || !ok || object.ClassName != class {
		return nil
	}
	array, _ := object.Native.(*jvm.Array)
	return array
}
