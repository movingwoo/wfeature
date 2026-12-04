package ktf

import (
	"encoding/binary"

	"github.com/movingwoo/wfeature/internal/armcore"
)

// IDBMgr opens a named database. The generated database and record vtables
// use private surface numbers because these handles are returned by methods,
// rather than created by a public class number.
const (
	nativeDBMgr        = 0x01001008
	nativeDBHandle     = 0xfffffff8
	nativeDBRecord     = 0xfffffff9
	nativeDBHandleSize = 12 + nativeMaxFileName
	nativeDBRecordSize = 24
	nativeDBMaxRecords = 1024
	nativeDBMaxFields  = 256
	nativeDBPrefix     = "db/"
)

func (p *NativePlatform) installDatabase() {
	c := p.client
	db, record := nativeInterfaceSurface(nativeDBHandle), nativeInterfaceSurface(nativeDBRecord)
	c.Serve(nativeInterfaceSurface(nativeDBMgr), 8, p.openDatabase)
	c.Serve(db, 0, c.interfaceRef(true, true))
	c.Serve(db, 4, c.interfaceRef(false, true))
	c.Serve(db, 0x0c, func(tr *armcore.Thread) (uint32, error) {
		obj, err := tr.Register(0)
		if err != nil || c.blocks[obj] < nativeDBHandleSize {
			return 0, err
		}
		return 0, c.core.Memory().Write(obj+8, []byte{0, 0, 0, 0})
	})
	c.Serve(db, 0x10, p.nextDatabaseRecord)
	c.Serve(db, 0x18, p.createDatabaseRecord)
	c.Serve(record, 0, c.interfaceRef(true, true))
	c.Serve(record, 4, p.releaseDatabaseRecord)
	c.Serve(record, 8, func(tr *armcore.Thread) (uint32, error) {
		obj, err := tr.Register(0)
		if err != nil || c.blocks[obj] < nativeDBRecordSize {
			return 0, err
		}
		idx, err := c.ReadWord(obj + 12)
		return idx + 1, err
	})
	c.Serve(record, 0x0c, p.updateDatabaseRecord)
	c.Serve(record, 0x18, p.nextDatabaseField)
	c.Serve(record, 0x20, p.readDatabaseWord)
}

// Records live alongside the ordinary save store, in a namespace distinct
// from a file manager's bare filenames. Their fields retain the guest's type,
// ID and length, followed by the field bytes; guest pointers never persist.
func (p *NativePlatform) databaseData(key string) ([]byte, bool, error) {
	if data, ok := p.written[key]; ok {
		return data, true, nil
	}
	return readNativeSave(p.saves, key)
}

func nativeDatabaseName(name string) (string, bool) {
	name = nativeFileKey(name)
	return name, name != "" && name != "." && name != ".." && name != "/" && len(name) < nativeMaxFileName
}

func (p *NativePlatform) openDatabase(thread *armcore.Thread) (uint32, error) {
	args, err := nativeArguments(thread, 3)
	if err != nil {
		return 0, err
	}
	name, err := p.readName(args[1])
	if err != nil {
		return 0, err
	}
	name, valid := nativeDatabaseName(name)
	if !valid || args[2] > 1 {
		return 0, nil
	}
	key := nativeDBPrefix + name
	data, ok, err := p.databaseData(key)
	if err != nil {
		return 0, err
	}
	if !ok {
		if args[2] == 0 {
			return 0, nil
		}
		p.keep(key, []byte{})
	} else if _, ok := nativeDatabaseRecords(data); !ok {
		return 0, nil
	}
	object, err := p.client.newInterfaceInstance(nativeDBHandle, nativeDBHandleSize)
	if err != nil {
		return 0, err
	}
	if err = p.client.core.Memory().Write(object+12, append([]byte(name), 0)); err != nil {
		p.client.Free(object)
		return 0, err
	}
	return object, nil
}

func nativeDatabaseRecords(data []byte) ([][]byte, bool) {
	if uint64(len(data)) > nativeMaxTransfer {
		return nil, false
	}
	var records [][]byte
	for len(data) > 0 {
		if len(records) >= nativeDBMaxRecords || len(data) < 4 {
			return nil, false
		}
		n := binary.LittleEndian.Uint32(data)
		data = data[4:]
		if uint64(n) > uint64(len(data)) || n == 0 {
			return nil, false
		}
		record := data[:n]
		if _, ok := nativeDatabaseFields(record); !ok {
			return nil, false
		}
		records = append(records, record)
		data = data[n:]
	}
	return records, true
}

func nativeDatabaseFields(record []byte) ([][]byte, bool) {
	var fields [][]byte
	for len(record) > 0 {
		if len(fields) >= nativeDBMaxFields || len(record) < 4 {
			return nil, false
		}
		n := int(binary.LittleEndian.Uint16(record[2:])) + 4
		if n > len(record) {
			return nil, false
		}
		fields = append(fields, record[:n])
		record = record[n:]
	}
	return fields, true
}

func (p *NativePlatform) recordsForDatabase(db uint32) (string, [][]byte, error) {
	if p.client.blocks[db] < nativeDBHandleSize {
		return "", nil, nil
	}
	name, err := p.readName(db + 12)
	if err != nil {
		return "", nil, err
	}
	name, valid := nativeDatabaseName(name)
	if !valid {
		return "", nil, nil
	}
	key := nativeDBPrefix + name
	data, ok, err := p.databaseData(key)
	if err != nil {
		return "", nil, err
	}
	if !ok {
		return "", nil, nil
	}
	records, ok := nativeDatabaseRecords(data)
	if !ok {
		return "", nil, nil
	}
	return key, records, nil
}

func (p *NativePlatform) collectDatabaseFields(address, count uint32) ([]byte, error) {
	if count == 0 || count > nativeDBMaxFields || uint64(address)+uint64(count)*8 > 1<<32 {
		return nil, nil
	}
	var record []byte
	for index := uint32(0); index < count; index++ {
		var field [8]byte
		if err := p.client.core.Memory().Read(address+index*8, field[:]); err != nil {
			return nil, err
		}
		n := int(binary.LittleEndian.Uint16(field[2:]))
		if uint64(len(record)+4+n) > nativeMaxTransfer {
			return nil, nil
		}
		record = append(record, field[:4]...)
		data := make([]byte, n)
		if n > 0 {
			if err := p.client.core.Memory().Read(binary.LittleEndian.Uint32(field[4:]), data); err != nil {
				return nil, err
			}
		}
		record = append(record, data...)
	}
	return record, nil
}

func (p *NativePlatform) storeDatabaseRecords(key string, records [][]byte) bool {
	n := 0
	for _, record := range records {
		n += 4 + len(record)
		if uint64(n) > nativeMaxTransfer {
			return false
		}
	}
	data := make([]byte, 0, n)
	for _, record := range records {
		data = binary.LittleEndian.AppendUint32(data, uint32(len(record)))
		data = append(data, record...)
	}
	p.keep(key, data)
	return true
}

func (p *NativePlatform) databaseRecord(db, index uint32) (uint32, error) {
	obj, err := p.client.newInterfaceInstance(nativeDBRecord, nativeDBRecordSize)
	if err != nil {
		return 0, err
	}
	var fields [8]byte
	binary.LittleEndian.PutUint32(fields[:], db)
	binary.LittleEndian.PutUint32(fields[4:], index)
	if err = p.client.core.Memory().Write(obj+8, fields[:]); err != nil {
		p.client.Free(obj)
		return 0, err
	}
	_, err = p.client.changeReference(db, true, true)
	return obj, err
}

func (p *NativePlatform) nextDatabaseRecord(tr *armcore.Thread) (uint32, error) {
	db, err := tr.Register(0)
	if err != nil {
		return 0, err
	}
	_, records, err := p.recordsForDatabase(db)
	if err != nil || len(records) == 0 {
		return 0, err
	}
	index, err := p.client.ReadWord(db + 8)
	if err != nil || uint64(index) >= uint64(len(records)) {
		return 0, err
	}
	object, err := p.databaseRecord(db, index)
	if err != nil {
		return 0, err
	}
	var cursor [4]byte
	binary.LittleEndian.PutUint32(cursor[:], index+1)
	return object, p.client.core.Memory().Write(db+8, cursor[:])
}

func (p *NativePlatform) createDatabaseRecord(tr *armcore.Thread) (uint32, error) {
	args, err := nativeArguments(tr, 3)
	if err != nil {
		return 0, err
	}
	key, records, err := p.recordsForDatabase(args[0])
	if err != nil || key == "" || len(records) >= nativeDBMaxRecords {
		return 0, err
	}
	data, err := p.collectDatabaseFields(args[1], args[2])
	if err != nil || len(data) == 0 {
		return 0, err
	}
	if !p.storeDatabaseRecords(key, append(records, data)) {
		return 0, nil
	}
	return p.databaseRecord(args[0], uint32(len(records)))
}

func (p *NativePlatform) updateDatabaseRecord(tr *armcore.Thread) (uint32, error) {
	args, err := nativeArguments(tr, 3)
	if err != nil || p.client.blocks[args[0]] < nativeDBRecordSize {
		return 0, err
	}
	ref, err := p.client.ReadFields(args[0]+8, 2)
	if err != nil {
		return 0, err
	}
	key, records, err := p.recordsForDatabase(ref[0])
	if err != nil || uint64(ref[1]) >= uint64(len(records)) {
		return 0, err
	}
	data, err := p.collectDatabaseFields(args[1], args[2])
	if err != nil || len(data) == 0 {
		return 0, err
	}
	records[ref[1]] = data
	if !p.storeDatabaseRecords(key, records) {
		return 0, nil
	}
	return 1, nil
}

func (p *NativePlatform) databaseField(record uint32) ([]byte, uint32, error) {
	if p.client.blocks[record] < nativeDBRecordSize {
		return nil, 0, nil
	}
	ref, err := p.client.ReadFields(record+8, 3)
	if err != nil {
		return nil, 0, err
	}
	_, records, err := p.recordsForDatabase(ref[0])
	if err != nil || uint64(ref[1]) >= uint64(len(records)) {
		return nil, 0, err
	}
	fields, _ := nativeDatabaseFields(records[ref[1]])
	if uint64(ref[2]) >= uint64(len(fields)) {
		return nil, 0, nil
	}
	return fields[ref[2]], ref[2], nil
}

func (p *NativePlatform) nextDatabaseField(tr *armcore.Thread) (uint32, error) {
	args, err := nativeArguments(tr, 3)
	if err != nil {
		return 0, err
	}
	field, index, err := p.databaseField(args[0])
	if err != nil || field == nil {
		return 0, err
	}
	for i, value := range []uint16{uint16(field[1]), binary.LittleEndian.Uint16(field[2:])} {
		if args[i+1] != 0 {
			var word [2]byte
			binary.LittleEndian.PutUint16(word[:], value)
			if err := p.client.core.Memory().Write(args[i+1], word[:]); err != nil {
				return 0, err
			}
		}
	}
	var cursors [8]byte
	binary.LittleEndian.PutUint32(cursors[:], index+1)
	binary.LittleEndian.PutUint32(cursors[4:], index)
	return uint32(field[0]), p.client.core.Memory().Write(args[0]+16, cursors[:])
}

func (p *NativePlatform) readDatabaseWord(tr *armcore.Thread) (uint32, error) {
	args, err := nativeArguments(tr, 2)
	if err != nil || p.client.blocks[args[0]] < nativeDBRecordSize {
		return 0, err
	}
	ref, err := p.client.ReadFields(args[0]+8, 4)
	if err != nil {
		return 0, err
	}
	_, records, err := p.recordsForDatabase(ref[0])
	if err != nil || uint64(ref[1]) >= uint64(len(records)) {
		return 0, err
	}
	fields, _ := nativeDatabaseFields(records[ref[1]])
	if ref[2] == 0 || uint64(ref[3]) >= uint64(len(fields)) {
		return 0, nil
	}
	field := fields[ref[3]]
	if field[0] != 2 || len(field) != 6 {
		return 0, nil
	}
	return 1, p.client.core.Memory().Write(args[1], field[4:])
}

func (p *NativePlatform) releaseDatabaseRecord(tr *armcore.Thread) (uint32, error) {
	obj, err := tr.Register(0)
	if err != nil || p.client.blocks[obj] < nativeDBRecordSize {
		return 0, err
	}
	db, err := p.client.ReadWord(obj + 8)
	if err != nil {
		return 0, err
	}
	left, err := p.client.changeReference(obj, false, true)
	if err == nil && left == 0 {
		_, err = p.client.changeReference(db, false, true)
	}
	return left, err
}
