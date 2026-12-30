package sourcewatch

import (
	"errors"
	"io"
	"runtime/metrics"
	"strings"

	"golang.org/x/net/html"
)

var errTangled = errors.New("its parts are nested too deeply, or tangled")

// maxParsed bounds what the parser may set aside for one page, in bytes. Where a
// page leaves tags open the parser repeats them, as a browser does, and a small
// page can be made to repeat them until the memory is full. The largest ordinary
// page takes a small part of this.
const maxParsed = 256 << 20

// parse parses a page as a browser does. The parser itself refuses one whose
// parts are nested more than 512 deep. What comes in several parts is read as one.
func parse(parts ...string) (*html.Node, error) {
	readers := make([]io.Reader, 0, len(parts))
	for start := setAside(); len(readers) < len(parts); {
		readers = append(readers, &metered{left: parts[len(readers)], start: start})
	}
	root, err := html.Parse(io.MultiReader(readers...))
	if err != nil {
		return nil, errTangled
	}
	return root, nil
}

// metered hands a page to the parser a little at a time, and stops when too much
// was set aside meanwhile. It counts for the whole program, which can only make it
// stop early: the check then fails, and says so.
type metered struct {
	left  string
	start uint64
	// piece is how much of left may still be handed over before the next few tags
	// are looked for. A piece can be the whole page, and looking for its end again
	// at each read would take longer the larger the page is.
	piece int
}

func (m *metered) Read(p []byte) (int, error) {
	if setAside()-m.start > maxParsed {
		return 0, errTangled
	}
	if m.left == "" {
		return 0, io.EOF
	}
	if m.piece == 0 {
		m.piece = m.next()
	}
	n := copy(p, m.left[:m.piece])
	m.left, m.piece = m.left[n:], m.piece-n
	return n, nil
}

// next is how much is handed over next: a few tags. What stands between two tags
// goes in one piece however long it is, because the parser moves what it holds of
// an unfinished one each time it is given more.
func (m *metered) next() int {
	const (
		tags  = 64
		least = 512
	)
	end := 0
	for seen := 0; seen < tags; {
		i := strings.IndexByte(m.left[end:], '<')
		if i < 0 {
			return len(m.left)
		}
		end += i + 1
		// Only a letter makes it a tag.
		if name := strings.TrimPrefix(m.left[end:min(end+2, len(m.left))], "/"); name != "" && (name[0]|0x20) >= 'a' && (name[0]|0x20) <= 'z' {
			seen++
		}
	}
	return max(end, min(least, len(m.left)))
}

// setAside is how many bytes the program has set aside since it started.
func setAside() uint64 {
	sample := []metrics.Sample{{Name: "/gc/heap/allocs:bytes"}}
	metrics.Read(sample)
	if sample[0].Value.Kind() != metrics.KindUint64 {
		return 0
	}
	return sample[0].Value.Uint64()
}
