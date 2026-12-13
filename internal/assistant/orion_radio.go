package assistant

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ICY inserts a one-byte block count followed by count*16 metadata bytes
// between fixed-size MP3 intervals. Never forward these bytes to the decoder.
type radioReader struct {
	src            io.Reader
	interval, left int
	update         func(string)
}

func newRadioReader(r io.Reader, header string, update func(string)) (*radioReader, error) {
	n, err := strconv.Atoi(header)
	if err != nil || n < 1 || n > 16<<20 {
		return nil, fmt.Errorf("invalid ICY interval")
	}
	return &radioReader{r, n, n, update}, nil
}

func (r *radioReader) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	if r.left == 0 {
		var size [1]byte
		if _, err := io.ReadFull(r.src, size[:]); err != nil {
			return 0, err
		}
		if size[0] > 0 {
			block := make([]byte, int(size[0])*16)
			if _, err := io.ReadFull(r.src, block); err != nil {
				return 0, err
			}
			if _, rest, ok := strings.Cut(string(block), "StreamTitle='"); ok {
				title, _, ok := strings.Cut(rest, "';")
				if !ok || !utf8.ValidString(title) {
					title = ""
				}
				r.update(mediaLabel(title))
			}
		}
		r.left = r.interval
	}
	n, err := r.src.Read(b[:min(len(b), r.left)])
	r.left -= n
	return n, err
}
