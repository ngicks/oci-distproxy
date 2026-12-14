package vrootdriver

import "io"

// writeBuffer buffers writes to w up to size bytes, as bufio.Writer does.
//
// bufio.Writer allocates the whole buffer when it is created. The registry
// opens a writer for every small file, such as a tag link, and a large
// buffer would then cost its full size for a few bytes. writeBuffer grows
// its buffer with the data it holds, up to size.
type writeBuffer struct {
	w    io.Writer
	buf  []byte
	size int
	err  error
}

// defaultWriteBufferSize is the size of bufio.NewWriter.
const defaultWriteBufferSize = 4096

// minWriteBufferGrowth is the first capacity of a buffer that grows.
const minWriteBufferGrowth = 512

func newWriteBuffer(w io.Writer, size int) *writeBuffer {
	if size <= 0 {
		size = defaultWriteBufferSize
	}

	return &writeBuffer{w: w, size: size}
}

// Write buffers p and writes the buffer to w each time it is full. A write
// of at least size bytes into an empty buffer goes to w directly.
func (b *writeBuffer) Write(p []byte) (int, error) {
	var n int

	for len(p) > 0 {
		if b.err != nil {
			return n, b.err
		}

		if len(b.buf) == 0 && len(p) >= b.size {
			written, err := b.w.Write(p)
			n += written
			b.err = err

			return n, err
		}

		take := min(b.size-len(b.buf), len(p))
		b.grow(take)
		b.buf = append(b.buf, p[:take]...)
		n += take
		p = p[take:]

		if len(b.buf) == b.size {
			if err := b.Flush(); err != nil {
				return n, err
			}
		}
	}

	return n, nil
}

// Flush writes the buffered data to w.
func (b *writeBuffer) Flush() error {
	if b.err != nil {
		return b.err
	}

	if len(b.buf) == 0 {
		return nil
	}

	written, err := b.w.Write(b.buf)
	if err == nil && written < len(b.buf) {
		err = io.ErrShortWrite
	}

	if err != nil {
		b.err = err
		return err
	}

	b.buf = b.buf[:0]

	return nil
}

// grow makes room for n more bytes, doubling the capacity up to size.
func (b *writeBuffer) grow(n int) {
	need := len(b.buf) + n
	if need <= cap(b.buf) {
		return
	}

	grown := make([]byte, len(b.buf), min(b.size, max(need, 2*cap(b.buf), minWriteBufferGrowth)))
	copy(grown, b.buf)
	b.buf = grown
}
