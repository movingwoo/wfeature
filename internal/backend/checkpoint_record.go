package backend

import (
	"bytes"
	"encoding"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strconv"
	"unicode/utf8"

	"github.com/movingwoo/wfeature/internal/audio/smaf"
)

type checkpointRecordLimits struct {
	encoded, decoded uint64
	nodes, depth     int
}

func defaultCheckpointRecordLimits() checkpointRecordLimits {
	return checkpointRecordLimits{encoded: checkpointRuntimeLimit, decoded: 256 << 20, nodes: 4 << 20, depth: 64}
}

// Checkpoint records contain only explicit, exported struct fields, scalars,
// arrays, slices and optional pointers. Object graphs use IDs. Fields added
// with a zero default can opt into the earlier wire shape with omitzero.
// Other JSON tags, dynamic maps, interfaces and custom codecs are unsupported.
type checkpointRecordWalk struct {
	limits checkpointRecordLimits
	bytes  uint64
	nodes  int
	fields map[reflect.Type]map[string]int
	audio  *checkpointAudioShape
}

// Versions 7, 8, 9, 10 and 11 added PCM controls, retained wave admission
// charges, frame phases, the FM voice of each sounding note with each channel's
// modulation, and the velocity of each sounding wave. Track each addition until the enclosing AudioState ends, since
// Version can follow its children. Unknown versions require the complete current
// shape; their semantic version checks remain the audio component's responsibility.
type checkpointAudioShape struct {
	version          uint32
	present, omitted uint8
}

const (
	checkpointAudioPCMFields uint8 = 1 << iota
	checkpointAudioWaveBudgetField
	checkpointAudioWavePhaseField
	checkpointAudioVoiceFields
	checkpointAudioWaveVelocityField
)

func checkpointAudioAddedField(t reflect.Type, name string) uint8 {
	switch t {
	case reflect.TypeFor[smaf.Event]():
		if name == "PCMChannel" {
			return checkpointAudioPCMFields
		}
	case reflect.TypeFor[AudioWaveState]():
		switch name {
		case "PCMChannel":
			return checkpointAudioPCMFields
		case "BudgetBytes":
			return checkpointAudioWaveBudgetField
		case "FramePhase":
			return checkpointAudioWavePhaseField
		case "Velocity":
			return checkpointAudioWaveVelocityField
		}
	case reflect.TypeFor[AudioOutputState]():
		if name == "PCMChannels" {
			return checkpointAudioPCMFields
		}
	case reflect.TypeFor[AudioVoiceState]():
		if name == "Voice" || name == "Pitch" {
			return checkpointAudioVoiceFields
		}
	case reflect.TypeFor[AudioChannelState]():
		if name == "Modulation" {
			return checkpointAudioVoiceFields
		}
	}
	return 0
}

func (walk *checkpointRecordWalk) charge(size uint64) error {
	if size > walk.limits.decoded-walk.bytes {
		return fmt.Errorf("checkpoint record allocation exceeds limit")
	}
	walk.bytes += size
	return nil
}

func (walk *checkpointRecordWalk) node(depth int) error {
	walk.nodes++
	if depth > walk.limits.depth || walk.nodes > walk.limits.nodes {
		return fmt.Errorf("checkpoint record depth or value count exceeds limit")
	}
	return nil
}

func (walk *checkpointRecordWalk) schema(t reflect.Type) (map[string]int, error) {
	if fields, ok := walk.fields[t]; ok {
		return fields, nil
	}
	for _, method := range []reflect.Type{reflect.TypeFor[json.Marshaler](), reflect.TypeFor[json.Unmarshaler](), reflect.TypeFor[encoding.TextMarshaler](), reflect.TypeFor[encoding.TextUnmarshaler]()} {
		if t.Implements(method) || reflect.PointerTo(t).Implements(method) {
			return nil, fmt.Errorf("checkpoint record has a custom JSON or text method")
		}
	}
	var fields map[string]int
	if t.Kind() == reflect.Struct {
		fields = make(map[string]int, t.NumField())
		for i := 0; i < t.NumField(); i++ {
			field := t.Field(i)
			tag := field.Tag.Get("json")
			if !field.IsExported() || field.Anonymous || (tag != "" && tag != ",omitzero") {
				return nil, fmt.Errorf("checkpoint record has an implicit or tagged field")
			}
			fields[field.Name] = i
		}
	}
	if walk.fields == nil {
		walk.fields = make(map[reflect.Type]map[string]int)
	}
	walk.fields[t] = fields
	return fields, nil
}

// EncodeCheckpointRecord bounds the encoded allocation before json.Marshal
// constructs its buffer. The conservative estimate includes escaped strings.
func EncodeCheckpointRecord(record any) ([]byte, error) {
	limits := defaultCheckpointRecordLimits()
	walk := checkpointRecordWalk{limits: limits}
	walk.limits.decoded = limits.encoded
	if err := walk.estimate(reflect.ValueOf(record), 0); err != nil {
		return nil, err
	}
	return json.Marshal(record)
}

func (walk *checkpointRecordWalk) estimate(value reflect.Value, depth int) error {
	if err := walk.node(depth); err != nil {
		return err
	}
	if !value.IsValid() {
		return fmt.Errorf("checkpoint record has no concrete type")
	}
	if _, err := walk.schema(value.Type()); err != nil {
		return err
	}
	if err := walk.charge(2); err != nil { // delimiters and separators
		return err
	}
	switch value.Kind() {
	case reflect.Pointer:
		if value.IsNil() {
			return walk.charge(4)
		}
		return walk.estimate(value.Elem(), depth+1)
	case reflect.Struct:
		if _, err := walk.schema(value.Type()); err != nil {
			return err
		}
		for i := 0; i < value.NumField(); i++ {
			if err := walk.charge(uint64(len(value.Type().Field(i).Name)) + 4); err != nil {
				return err
			}
			if err := walk.estimate(value.Field(i), depth+1); err != nil {
				return err
			}
		}
	case reflect.Slice, reflect.Array:
		if value.Kind() == reflect.Slice && value.IsNil() {
			return walk.charge(4)
		}
		if value.Kind() == reflect.Slice && value.Type().Elem().Kind() == reflect.Uint8 {
			return walk.charge((uint64(value.Len())+2)/3*4 + 2)
		}
		if value.Len() > walk.limits.nodes-walk.nodes {
			return fmt.Errorf("checkpoint record array count exceeds limit")
		}
		for i := 0; i < value.Len(); i++ {
			if err := walk.estimate(value.Index(i), depth+1); err != nil {
				return err
			}
		}
	case reflect.String:
		if !utf8.ValidString(value.String()) {
			return fmt.Errorf("checkpoint record string is not UTF-8")
		}
		return walk.charge(uint64(value.Len())*6 + 2)
	case reflect.Bool:
		return walk.charge(5)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return walk.charge(32)
	default:
		return fmt.Errorf("checkpoint record has unsupported type %s", value.Type())
	}
	return nil
}

// CheckpointRecordVersion reads the Version a platform record begins with,
// without decoding the rest, so a platform can choose which of its record
// layouts to decode the record as. EncodeCheckpointRecord writes a struct's
// fields in order, and every platform record leads with its Version.
func CheckpointRecordVersion(data []byte) (uint32, error) {
	if uint64(len(data)) > defaultCheckpointRecordLimits().encoded {
		return 0, fmt.Errorf("%w: checkpoint record byte count is invalid", ErrCheckpointDamaged)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	open, err := decoder.Token()
	if err != nil || open != json.Delim('{') {
		return 0, fmt.Errorf("%w: checkpoint record does not begin with an object", ErrCheckpointDamaged)
	}
	key, err := decoder.Token()
	if err != nil || key != "Version" {
		return 0, fmt.Errorf("%w: checkpoint record does not begin with its version", ErrCheckpointDamaged)
	}
	value, err := decoder.Token()
	number, ok := value.(json.Number)
	if err != nil || !ok {
		return 0, fmt.Errorf("%w: checkpoint record version is not a number", ErrCheckpointDamaged)
	}
	version, err := strconv.ParseUint(string(number), 10, 32)
	if err != nil {
		return 0, fmt.Errorf("%w: checkpoint record version is invalid", ErrCheckpointDamaged)
	}
	return uint32(version), nil
}

// DecodeCheckpointRecord performs a schema-aware token pass before allocating
// typed slices. A short array of empty objects must not allocate a huge backing
// array merely because each destination struct is large. Failed decoding leaves
// the destination untouched. Component validators still check semantic values.
func DecodeCheckpointRecord(data []byte, destination any) error {
	value := reflect.ValueOf(destination)
	if !value.IsValid() || value.Kind() != reflect.Pointer || value.IsNil() {
		return fmt.Errorf("checkpoint record destination must be a non-nil pointer")
	}
	t := value.Elem().Type()
	if err := inspectCheckpointRecord(data, t, defaultCheckpointRecordLimits()); err != nil {
		return fmt.Errorf("%w: %v", ErrCheckpointDamaged, err)
	}
	temporary := reflect.New(t)
	if err := json.Unmarshal(data, temporary.Interface()); err != nil {
		return fmt.Errorf("%w: %v", ErrCheckpointDamaged, err)
	}
	value.Elem().Set(temporary.Elem())
	return nil
}

func inspectCheckpointRecord(data []byte, t reflect.Type, limits checkpointRecordLimits) error {
	if uint64(len(data)) > limits.encoded || !utf8.Valid(data) {
		return fmt.Errorf("checkpoint record byte count or UTF-8 is invalid")
	}
	walk := checkpointRecordWalk{limits: limits}
	if err := walk.charge(uint64(t.Size())); err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	if err := walk.inspect(decoder, token, t, 0); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return fmt.Errorf("checkpoint record has trailing data")
	}
	return nil
}

func (walk *checkpointRecordWalk) inspect(decoder *json.Decoder, token json.Token, t reflect.Type, depth int) error {
	if err := walk.node(depth); err != nil {
		return err
	}
	if _, err := walk.schema(t); err != nil {
		return err
	}
	if t.Kind() == reflect.Pointer {
		if token == nil {
			return nil
		}
		if err := walk.charge(uint64(t.Elem().Size())); err != nil {
			return err
		}
		return walk.inspect(decoder, token, t.Elem(), depth+1)
	}
	invalid := func() error { return fmt.Errorf("checkpoint record value does not match %s", t) }
	switch t.Kind() {
	case reflect.Struct:
		if token != json.Delim('{') {
			return invalid()
		}
		var audio *checkpointAudioShape
		if t == reflect.TypeFor[AudioState]() {
			previous := walk.audio
			audio = &checkpointAudioShape{}
			walk.audio = audio
			defer func() { walk.audio = previous }()
		}
		fields, err := walk.schema(t)
		if err != nil {
			return err
		}
		seen := make([]bool, t.NumField())
		for decoder.More() {
			key, err := decoder.Token()
			if err != nil {
				return err
			}
			name, ok := key.(string)
			index, exists := fields[name]
			if !ok || !exists || seen[index] {
				return fmt.Errorf("checkpoint record has an unknown or repeated field")
			}
			seen[index] = true
			item, err := decoder.Token()
			if err != nil {
				return err
			}
			if err := walk.inspect(decoder, item, t.Field(index).Type, depth+1); err != nil {
				return err
			}
			if audio != nil && name == "Version" {
				// The field inspection already validated the uint32 token.
				version, _ := strconv.ParseUint(string(item.(json.Number)), 10, 32)
				audio.version = uint32(version)
			}
		}
		for index, present := range seen {
			var added uint8
			if walk.audio != nil {
				added = checkpointAudioAddedField(t, t.Field(index).Name)
			}
			if added != 0 {
				if present {
					walk.audio.present |= added
				} else {
					walk.audio.omitted |= added
				}
			} else if !present && t.Field(index).Tag.Get("json") != ",omitzero" {
				return fmt.Errorf("checkpoint record is missing fields")
			}
		}
		end, err := decoder.Token()
		if err != nil || end != json.Delim('}') {
			return invalid()
		}
		if audio != nil {
			required := checkpointAudioPCMFields | checkpointAudioWaveBudgetField | checkpointAudioWavePhaseField | checkpointAudioVoiceFields | checkpointAudioWaveVelocityField
			switch audio.version {
			case 6:
				required = 0
			case 7:
				required = checkpointAudioPCMFields
			case 8:
				required = checkpointAudioPCMFields | checkpointAudioWaveBudgetField
			case 9:
				required = checkpointAudioPCMFields | checkpointAudioWaveBudgetField | checkpointAudioWavePhaseField
			case 10:
				required = checkpointAudioPCMFields | checkpointAudioWaveBudgetField | checkpointAudioWavePhaseField | checkpointAudioVoiceFields
			}
			if audio.present&^required != 0 {
				return fmt.Errorf("version %d audio checkpoint contains newer fields", audio.version)
			}
			if audio.omitted&required != 0 {
				return fmt.Errorf("audio checkpoint is missing versioned fields")
			}
		}
	case reflect.Slice, reflect.Array:
		if t.Kind() == reflect.Slice && token == nil {
			return nil
		}
		if t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8 {
			encoded, ok := token.(string)
			if !ok {
				return invalid()
			}
			return walk.charge(2 * uint64(base64.StdEncoding.DecodedLen(len(encoded))))
		}
		if token != json.Delim('[') {
			return invalid()
		}
		count := 0
		for decoder.More() {
			if t.Kind() == reflect.Slice {
				// Allow for the standard decoder's growing backing array.
				if err := walk.charge(2 * uint64(t.Elem().Size())); err != nil {
					return err
				}
			} else if count >= t.Len() {
				return invalid()
			}
			count++
			item, err := decoder.Token()
			if err != nil {
				return err
			}
			if err := walk.inspect(decoder, item, t.Elem(), depth+1); err != nil {
				return err
			}
		}
		end, err := decoder.Token()
		if err != nil || end != json.Delim(']') || t.Kind() == reflect.Array && count != t.Len() {
			return invalid()
		}
	case reflect.String:
		value, ok := token.(string)
		if !ok {
			return invalid()
		}
		return walk.charge(2 * uint64(len(value)))
	case reflect.Bool:
		if _, ok := token.(bool); !ok {
			return invalid()
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		number, ok := token.(json.Number)
		if !ok {
			return invalid()
		}
		var err error
		switch t.Kind() {
		case reflect.Float32, reflect.Float64:
			_, err = strconv.ParseFloat(string(number), t.Bits())
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			_, err = strconv.ParseInt(string(number), 10, t.Bits())
		default:
			_, err = strconv.ParseUint(string(number), 10, t.Bits())
		}
		if err != nil {
			return invalid()
		}
	default:
		return invalid()
	}
	return nil
}
