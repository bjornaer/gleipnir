// Read-only access to ZIM archives (https://wiki.openzim.org/wiki/ZIM_file_format).
//
// Not libzim: that's C++, and gleip ships as one static binary for six platforms (CGO_ENABLED=0).
// The pure-Go readers around keep every cluster or directory entry in RAM, which rules out large archives.
// ponytail: no xz clusters (archives made before ~2021) and no split .zimaa files; both fail with a clear error.
package main

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/klauspost/compress/zstd"
)

const maxBlob = 256 << 20 // sizes come from the file, so don't trust them

var unzstd, _ = zstd.NewReader(nil, zstd.WithDecoderMaxMemory(maxBlob))

type zim struct {
	f                             io.ReaderAt
	close                         func() error
	id                            string
	content                       byte // namespace holding articles: 'C', or 'A' in older files
	entries, clusters             uint32
	urlPtr, clusterPtr, endOfData uint64
	mimes                         []string

	mu     sync.Mutex // guards the one cached cluster
	cached uint32
	data   []byte
}

type zimEntry struct {
	ns            byte
	mime          string
	path, title   string
	redirect      bool
	target        uint32 // entry index, for redirects
	cluster, blob uint32
}

func openZim(path string) (*zim, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	z := &zim{f: f, close: f.Close}
	if err := z.readHeader(); err != nil {
		f.Close()
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if fi, err := f.Stat(); err != nil || uint64(fi.Size()) < z.endOfData {
		f.Close()
		return nil, fmt.Errorf("%s: incomplete download", path)
	}
	return z, nil
}

func (z *zim) readHeader() error {
	h, err := z.read(0, 80)
	if err != nil || binary.LittleEndian.Uint32(h) != 0x44D495A {
		return errors.New("not a ZIM file")
	}
	u32, u64 := binary.LittleEndian.Uint32, binary.LittleEndian.Uint64
	z.id = hex.EncodeToString(h[8:24])
	z.entries, z.clusters = u32(h[24:]), u32(h[28:])
	z.urlPtr, z.clusterPtr, z.endOfData = u64(h[32:]), u64(h[48:]), u64(h[72:])
	z.content = 'A'
	if binary.LittleEndian.Uint16(h[4:]) >= 6 && binary.LittleEndian.Uint16(h[6:]) >= 1 {
		z.content = 'C'
	}
	list := make([]byte, 64<<10)
	n, err := z.f.ReadAt(list, int64(u64(h[56:])))
	if err != nil && err != io.EOF {
		return err
	}
	list, _, ok := bytes.Cut(list[:n], []byte{0, 0})
	if !ok {
		return errors.New("bad MIME list")
	}
	z.mimes = strings.Split(string(list), "\x00")
	return nil
}

func (z *zim) read(off, n uint64) ([]byte, error) {
	if n > maxBlob || off > 1<<62 {
		return nil, errors.New("corrupt archive: implausible size")
	}
	b := make([]byte, n)
	_, err := z.f.ReadAt(b, int64(off))
	return b, err
}

func (z *zim) pointer(table uint64, i uint32) (uint64, error) {
	b, err := z.read(table+8*uint64(i), 8)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint64(b), nil
}

func (z *zim) entry(i uint32) (e zimEntry, err error) {
	if i >= z.entries {
		return e, errors.New("corrupt archive: entry out of range")
	}
	off, err := z.pointer(z.urlPtr, i)
	if err != nil {
		return e, err
	}
	for size := 512; size <= 128<<10; size *= 4 { // almost every entry fits the first read
		b := make([]byte, size)
		n, err := z.f.ReadAt(b, int64(off))
		if b = b[:n]; n < 16 {
			return e, fmt.Errorf("corrupt archive: short entry (%v)", err)
		}
		u32 := binary.LittleEndian.Uint32
		mime := binary.LittleEndian.Uint16(b)
		e.ns = b[3]
		text := b[16:]
		if mime == 0xffff {
			e.redirect, e.target, text = true, u32(b[8:]), b[12:]
		} else {
			e.cluster, e.blob = u32(b[8:]), u32(b[12:])
			if int(mime) < len(z.mimes) {
				e.mime = z.mimes[mime]
			}
		}
		if parts := bytes.SplitN(text, []byte{0}, 3); len(parts) == 3 {
			e.path, e.title = string(parts[0]), string(parts[1])
			return e, nil
		}
	}
	return e, errors.New("corrupt archive: unterminated entry")
}

func (z *zim) blob(e zimEntry) ([]byte, error) {
	if e.cluster >= z.clusters {
		return nil, errors.New("corrupt archive: cluster out of range")
	}
	start, err := z.pointer(z.clusterPtr, e.cluster)
	if err != nil {
		return nil, err
	}
	info, err := z.read(start, 1)
	if err != nil {
		return nil, err
	}
	width := uint64(4)
	if info[0]&0x10 != 0 {
		width = 8
	}
	// offsets finds the blob through any byte source: the file itself, or a decompressed cluster.
	slice := func(read func(off, n uint64) ([]byte, error)) ([]byte, error) {
		b, err := read(uint64(e.blob)*width, 2*width)
		if err != nil {
			return nil, err
		}
		from, to := uint64(binary.LittleEndian.Uint32(b)), uint64(binary.LittleEndian.Uint32(b[4:]))
		if width == 8 {
			from, to = binary.LittleEndian.Uint64(b), binary.LittleEndian.Uint64(b[8:])
		}
		if to < from {
			return nil, errors.New("corrupt archive: bad blob offsets")
		}
		return read(from, to-from)
	}
	switch info[0] & 0x0f {
	case 0, 1: // stored as is
		return slice(func(off, n uint64) ([]byte, error) { return z.read(start+1+off, n) })
	case 5: // zstd
	default:
		return nil, errors.New("archive uses an old compression gleip can't read; download a newer version of it")
	}
	z.mu.Lock()
	defer z.mu.Unlock()
	if z.data == nil || z.cached != e.cluster {
		end := z.endOfData
		if e.cluster+1 < z.clusters {
			if end, err = z.pointer(z.clusterPtr, e.cluster+1); err != nil {
				return nil, err
			}
		}
		if end <= start {
			return nil, errors.New("corrupt archive: bad cluster bounds")
		}
		packed, err := z.read(start+1, end-start-1)
		if err != nil {
			return nil, err
		}
		if z.data, err = unzstd.DecodeAll(packed, nil); err != nil {
			z.data = nil
			return nil, err
		}
		z.cached = e.cluster
	}
	return slice(func(off, n uint64) ([]byte, error) {
		if size := uint64(len(z.data)); off > size || n > size-off {
			return nil, errors.New("corrupt archive: blob out of range")
		}
		return bytes.Clone(z.data[off : off+n]), nil
	})
}

// get looks an entry up by namespace and path, following redirects.
func (z *zim) get(ns byte, path string) (zimEntry, []byte, error) {
	lo, hi := uint32(0), z.entries
	for lo < hi {
		mid := lo + (hi-lo)/2
		e, err := z.entry(mid)
		if err != nil {
			return e, nil, err
		}
		switch c := cmp.Or(cmp.Compare(e.ns, ns), strings.Compare(e.path, path)); {
		case c < 0:
			lo = mid + 1
		case c > 0:
			hi = mid
		default:
			for hops := 0; e.redirect && hops < 8; hops++ {
				if e, err = z.entry(e.target); err != nil {
					return e, nil, err
				}
			}
			if e.redirect {
				return e, nil, errors.New("redirect loop")
			}
			b, err := z.blob(e)
			return e, b, err
		}
	}
	return zimEntry{}, nil, os.ErrNotExist
}

func (z *zim) meta(name string) string {
	_, b, _ := z.get('M', name)
	return strings.TrimSpace(string(b))
}

// articles lists the HTML and PDF pages in cluster order, so reading them in turn decompresses each cluster once.
// Redirects are skipped: their targets are in the list anyway.
func (z *zim) articles() ([]uint32, error) {
	type at struct{ entry, cluster, blob uint32 }
	var found []at
	for i := range z.entries {
		e, err := z.entry(i)
		if err != nil {
			return nil, err
		}
		if e.ns == z.content && !e.redirect && (strings.HasPrefix(e.mime, "text/html") || e.mime == "application/pdf") {
			found = append(found, at{i, e.cluster, e.blob})
		}
	}
	slices.SortFunc(found, func(a, b at) int {
		return cmp.Or(cmp.Compare(a.cluster, b.cluster), cmp.Compare(a.blob, b.blob))
	})
	ids := make([]uint32, len(found))
	for i, a := range found {
		ids[i] = a.entry
	}
	return ids, nil
}
