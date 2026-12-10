package capture

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// FFmpeg writes H.264 as FLV to stdout. FLV frames every packet with its length, so a frame is complete
// as soon as its tag has been read (no waiting for the next start code).

const (
	flvTagVideo = 9
	avcCodecID  = 7
)

// Packet is a video tag from the FLV stream.
type Packet struct {
	SeqHeader bool   // AVCDecoderConfigurationRecord (avcC)
	Key       bool   // Keyframe (IDR)
	Data      []byte // avcC, or an access unit in AVCC format (4-byte length prefixes)
}

type flvReader struct {
	r   *bufio.Reader
	hdr [11]byte
}

func newFLVReader(r io.Reader) (*flvReader, error) {
	br := bufio.NewReaderSize(r, 1<<20)
	var h [13]byte // 9 bytes header + PreviousTagSize0
	if _, err := io.ReadFull(br, h[:]); err != nil {
		return nil, err
	}
	if string(h[:3]) != "FLV" {
		return nil, errors.New("not an FLV stream")
	}
	if off := binary.BigEndian.Uint32(h[5:9]); off != 9 {
		if _, err := br.Discard(int(off) - 9); err != nil {
			return nil, err
		}
	}
	return &flvReader{r: br}, nil
}

// Next returns the next video packet; other tags are skipped.
func (f *flvReader) Next() (Packet, error) {
	for {
		if _, err := io.ReadFull(f.r, f.hdr[:]); err != nil {
			return Packet{}, err
		}
		typ := f.hdr[0] & 0x1f
		size := int(f.hdr[1])<<16 | int(f.hdr[2])<<8 | int(f.hdr[3])
		body := make([]byte, size+4) // + PreviousTagSize
		if _, err := io.ReadFull(f.r, body); err != nil {
			return Packet{}, err
		}
		body = body[:size]
		if typ != flvTagVideo {
			continue
		}
		if size < 5 {
			return Packet{}, fmt.Errorf("video tag too short (%d)", size)
		}
		if body[0]&0x0f != avcCodecID {
			return Packet{}, fmt.Errorf("unexpected FLV codec %d", body[0]&0x0f)
		}
		frameType := body[0] >> 4
		switch body[1] { // AVCPacketType
		case 0:
			return Packet{SeqHeader: true, Data: body[5:]}, nil
		case 1:
			return Packet{Key: frameType == 1, Data: body[5:]}, nil
		default: // end of sequence
			continue
		}
	}
}

// CodecString derives the WebCodecs codec string (avc1.PPCCLL) from an avcC record.
func CodecString(avcC []byte) (string, error) {
	if len(avcC) < 4 || avcC[0] != 1 {
		return "", errors.New("invalid avcC record")
	}
	return fmt.Sprintf("avc1.%02x%02x%02x", avcC[1], avcC[2], avcC[3]), nil
}
