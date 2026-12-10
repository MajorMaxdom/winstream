package audio

import (
	"bufio"
	"errors"
	"io"
)

// oggReader zerlegt einen Ogg-Strom (ein logischer Strom) in Pakete.
type oggReader struct {
	r    *bufio.Reader
	lace []byte // noch nicht gelesene Segmentlängen der aktuellen Seite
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
				return nil, errors.New("kein Ogg-Strom")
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
		if n < 255 { // eine Länge unter 255 beendet das Paket
			return pkt, nil
		}
	}
}
