package audio

import (
	"bufio"
	"errors"
	"io"
)

// oggReader splits an Ogg stream (one logical stream) into packets.
type oggReader struct {
	r    *bufio.Reader
	lace []byte // segment lengths of the current page that have not been read yet
}

func newOggReader(r io.Reader) *oggReader { return &oggReader{r: bufio.NewReader(r)} }

func (o *oggReader) next() ([]byte, error) {
	var pkt []byte
	for {
		for len(o.lace) == 0 {
			var h [27]byte
			if _, err := io.ReadFull(o.r, h[:]); err != nil {
				return nil, err
			}
			if string(h[:4]) != "OggS" {
				return nil, errors.New("not an Ogg stream")
			}
			o.lace = make([]byte, h[26])
			if _, err := io.ReadFull(o.r, o.lace); err != nil {
				return nil, err
			}
		}
		n := int(o.lace[0])
		o.lace = o.lace[1:]
		old := len(pkt)
		pkt = append(pkt, make([]byte, n)...)
		if _, err := io.ReadFull(o.r, pkt[old:]); err != nil {
			return nil, err
		}
		if n < 255 { // a length below 255 ends the packet
			return pkt, nil
		}
	}
}
