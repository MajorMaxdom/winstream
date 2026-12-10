package capture

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func flvTag(typ byte, body []byte) []byte {
	var b bytes.Buffer
	b.WriteByte(typ)
	b.Write([]byte{byte(len(body) >> 16), byte(len(body) >> 8), byte(len(body))})
	b.Write(make([]byte, 7)) // timestamp + stream ID
	b.Write(body)
	var prev [4]byte
	binary.BigEndian.PutUint32(prev[:], uint32(11+len(body)))
	b.Write(prev[:])
	return b.Bytes()
}

func TestFLVReader(t *testing.T) {
	avcC := []byte{1, 0x64, 0x00, 0x2a, 0xff}
	var s bytes.Buffer
	s.Write([]byte{'F', 'L', 'V', 1, 1, 0, 0, 0, 9, 0, 0, 0, 0})
	s.Write(flvTag(18, []byte("metadata")))
	s.Write(flvTag(9, append([]byte{0x17, 0, 0, 0, 0}, avcC...)))
	s.Write(flvTag(9, []byte{0x17, 1, 0, 0, 0, 0, 0, 0, 1, 0x65}))
	s.Write(flvTag(9, []byte{0x27, 1, 0, 0, 0, 0, 0, 0, 1, 0x41}))

	r, err := newFLVReader(&s)
	if err != nil {
		t.Fatal(err)
	}
	p, err := r.Next()
	if err != nil || !p.SeqHeader || !bytes.Equal(p.Data, avcC) {
		t.Fatalf("sequence header: %+v %v", p, err)
	}
	p, _ = r.Next()
	if !p.Key || p.Data[4] != 0x65 {
		t.Fatalf("expected a keyframe: %+v", p)
	}
	p, _ = r.Next()
	if p.Key || p.Data[4] != 0x41 {
		t.Fatalf("expected a delta frame: %+v", p)
	}
	if _, err := r.Next(); err == nil {
		t.Fatal("expected EOF")
	}
}

func TestCodecString(t *testing.T) {
	s, err := CodecString([]byte{1, 0x64, 0x00, 0x2a})
	if err != nil || s != "avc1.64002a" {
		t.Fatalf("got %q %v", s, err)
	}
	if _, err := CodecString([]byte{0}); err == nil {
		t.Fatal("error expected")
	}
}
