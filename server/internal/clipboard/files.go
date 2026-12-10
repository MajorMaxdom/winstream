package clipboard

import (
	"encoding/binary"
	"errors"
	"unicode/utf16"
)

var errFiles = errors.New("not a readable list of files")

// encodeDrop builds a CF_HDROP structure (DROPFILES with Unicode paths) like Explorer does when copying.
func encodeDrop(paths []string) []byte {
	b := make([]byte, 20)
	binary.LittleEndian.PutUint32(b[0:], 20) // start of the paths
	binary.LittleEndian.PutUint32(b[16:], 1) // fWide
	for _, p := range paths {
		for _, u := range append(utf16.Encode([]rune(p)), 0) {
			b = binary.LittleEndian.AppendUint16(b, u)
		}
	}
	return append(b, 0, 0)
}

func decodeDrop(b []byte) ([]string, error) {
	if len(b) < 20 || binary.LittleEndian.Uint32(b[16:]) == 0 {
		return nil, errFiles
	}
	off := int(binary.LittleEndian.Uint32(b))
	if off < 20 || off > len(b) {
		return nil, errFiles
	}
	var out []string
	var cur []uint16
	for i := off; i+2 <= len(b); i += 2 {
		u := binary.LittleEndian.Uint16(b[i:])
		if u != 0 {
			cur = append(cur, u)
			continue
		}
		if len(cur) == 0 {
			break // empty entry = end
		}
		out = append(out, string(utf16.Decode(cur)))
		cur = nil
	}
	if len(out) == 0 {
		return nil, errFiles
	}
	return out, nil
}
