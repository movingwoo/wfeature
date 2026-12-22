package smaf

import "encoding/binary"

const (
	sampleEncodingVersion = 2
	drumEncodingVersion   = 3
	romVoiceVersion       = 4
	romVoiceBytes         = 10
	ignoreKeyOff          = 1 << 3
	sustainWithPedal      = 1 << 1
	sampleHeaderBytes     = 13
	maxSampleBlockBytes   = 8 << 10
	// MaxSampleVoiceBytes bounds all compressed instruments in one sound,
	// including copies when multiple voices name the same wave.
	MaxSampleVoiceBytes = 16 << 10
)

// ValidVoiceEncoding checks the self-contained voice data a checkpoint or
// owned sink can carry. An extended drum names a preset, never ROM bytes.
// The same applies to records with the drum's own synthesis registers.
func ValidVoiceEncoding(data []byte) bool {
	if IsSampleVoice(data) {
		return len(data) > sampleHeaderBytes && validSampleHeader(data, len(data)-sampleHeaderBytes)
	}
	if len(data) == romVoiceBytes && data[0] == romVoiceVersion {
		return validSampleRegisters(data) && data[9] < 7
	}
	if len(data) == 2 && data[0] == drumEncodingVersion {
		return data[1]&^ignoreKeyOff < 7
	}
	_, ok := DecodeVoice(data)
	return ok
}

// DrumUsesKeyOff reports whether a sampled drum or its ROM substitute
// enters release at the score's note-off. Ordinary kit hits ring out.
func DrumUsesKeyOff(data []byte) bool {
	switch {
	case IsSampleVoice(data) && len(data) > sampleHeaderBytes, len(data) == romVoiceBytes && data[0] == romVoiceVersion:
		return data[4]&ignoreKeyOff == 0
	case len(data) == 2 && data[0] == drumEncodingVersion:
		return data[1]&ignoreKeyOff == 0
	}
	return false
}

// SampleIgnoresPedal reports whether this melodic loop lacks SUS. The
// renderer treats the last two frames or fewer as a one-shot instead.
func SampleIgnoresPedal(data []byte) bool {
	if !IsSampleVoice(data) || !ValidVoiceEncoding(data) || data[4]&sustainWithPedal != 0 {
		return false
	}
	loop := binary.BigEndian.Uint16(data[9:])
	end := binary.BigEndian.Uint16(data[11:])
	return end-loop > 2
}

func validSampleRegisters(data []byte) bool {
	rate := binary.BigEndian.Uint16(data[1:])
	return rate > 0 && rate <= 48000 && data[3] < 4 && data[6]>>4 != 0
}

func validSampleHeader(data []byte, size int) bool {
	loop := binary.BigEndian.Uint16(data[9:])
	end := binary.BigEndian.Uint16(data[11:])
	return validSampleRegisters(data) &&
		loop <= end && end > 0 && size <= maxSampleBlockBytes && int(end) <= 2*size
}

// IsMobileVoiceSetup identifies the original setup traffic a page that
// receives versioned voice slots can omit. Keep device commands separate.
func IsMobileVoiceSetup(message []byte) bool {
	m := mobileExclusive(message)
	return len(m) >= 10 && m[4] == 1 || len(m) >= 7 && m[4] == 3
}

// IsSampleVoice identifies a compressed voice, before validation.
func IsSampleVoice(data []byte) bool {
	return len(data) > 0 && data[0] == sampleEncodingVersion
}

// mobileExclusive strips the framing shared by both mobile packing forms.
func mobileExclusive(message []byte) []byte {
	if len(message) > 0 && message[0] == 0xf0 {
		message = message[1:]
	}
	if len(message) > 0 && message[len(message)-1] == 0xf7 {
		message = message[:len(message)-1]
	}
	if len(message) < 5 || message[0] != 0x43 || message[1] != 0x79 ||
		(message[2] != 6 && message[2] != 7) || message[3] != 0x7f {
		return nil
	}
	return message
}

func mobileBytes(form byte, data []byte) []byte {
	if form == 7 {
		return data
	}
	if len(data)%8 == 1 {
		return nil
	}
	for _, b := range data {
		if b > 127 {
			return nil
		}
	}
	return unpackSevenBit(data)
}

// Only unambiguous, static ADPCM blocks are supported. A second
// declaration invalidates the ID, even when the second tag is unknown.
// Check the size before unpacking each ID at most once, even if a file
// repeats an invalid voice many times. There are at most 128 local IDs.
func sampleBlocks(file *File) map[byte][]byte {
	blocks := make(map[byte][]byte)
	forEachVoiceMessage(file, func(time uint32, message []byte) bool {
		m := mobileExclusive(message)
		if len(m) < 7 || m[4] != 3 || m[5] >= 128 {
			return true
		}
		id := m[5]
		if _, seen := blocks[id]; seen || time != 0 || m[6] != 0 || len(m)-7 > maxSampleBlockBytes+(maxSampleBlockBytes+6)/7 {
			blocks[id] = nil
		} else {
			blocks[id] = mobileBytes(m[2], m[7:])
		}
		return true
	})
	return blocks
}

func parseSampleExclusive(message []byte) (voiceKey, []byte) {
	m := mobileExclusive(message)
	if len(m) < 10 || m[4] != 1 || m[9] != 1 || len(m) > 29 {
		return voiceKey{}, nil
	}
	body := mobileBytes(m[2], m[10:])
	if len(body) != 16 {
		return voiceKey{}, nil
	}
	key := voiceKey{bankMSB: m[5], bankLSB: m[6], program: m[7], drumNote: m[8]}
	return key, body
}

func (table *voiceTable) sampleVoice(key voiceKey, body []byte) []byte {
	id := body[15]
	// Outside the standard kit a key alone says little about the hit.
	// Preserve the key for note ownership and use the ROM selector only
	// to choose the Host's own substitute. Ordinary keys need no slot
	// unless the file supplies usable pitch, level and envelope registers.
	if id >= 0x80 && id <= 0x86 && key.bankMSB == 0x7d && key.drumNote != 0 {
		// A kit key with its own registers can tune a different substitute
		// even inside the standard kit. Share the local sample register layout.
		var data [romVoiceBytes]byte
		data[0], data[9] = romVoiceVersion, id&7
		copySampleRegisters(data[:], body)
		if validSampleRegisters(data[:]) {
			return data[:]
		}
		if key.drumNote < 35 || key.drumNote > 81 {
			// Bit 3 follows the same XOF register as a local sample.
			return []byte{drumEncodingVersion, id&7 | body[4]&ignoreKeyOff}
		}
		return nil
	}
	if id >= 128 || body[3]&3 != 0 {
		return nil
	}
	if table.blocks == nil {
		table.blocks = sampleBlocks(table.file)
	}
	samples := table.blocks[id]
	if len(samples) == 0 || table.sampleBytes+sampleHeaderBytes+len(samples) > MaxSampleVoiceBytes {
		return nil
	}
	// Version, rate at middle C, LFO, envelope and level registers,
	// loop and end in decoded frames, then the low-nibble-first ADPCM.
	var data [sampleHeaderBytes]byte
	data[0] = sampleEncodingVersion
	copySampleRegisters(data[:], body)
	copy(data[9:13], body[11:15])
	if !validSampleHeader(data[:], len(samples)) {
		return nil
	}
	table.sampleBytes += len(data) + len(samples)
	return append(data[:], samples...)
}

func copySampleRegisters(data, body []byte) {
	copy(data[1:3], body[:2])
	data[3] = body[3] >> 6
	copy(data[4:9], body[4:9])
}
