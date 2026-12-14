package difftext

import (
	"bytes"
	"testing"
)

// feed writes data into in in chunk-sized pieces, as a streamed read would.
func feed(in *Input, data []byte, chunk int) {
	for len(data) > 0 {
		n := min(chunk, len(data))
		_, _ = in.Write(data[:n])
		data = data[n:]
	}
}

// TestInputDecisionsMatchWholeContent proves Input reaches the same binary, size and
// text answers the whole-content decisions reach, whatever the write chunking.
func TestInputDecisionsMatchWholeContent(t *testing.T) {
	text := bytes.Repeat([]byte("line of text\n"), 1000)
	binary := append(bytes.Repeat([]byte("x"), 100), 0)
	binary = append(binary, bytes.Repeat([]byte("y"), 3*binaryScanLimit)...)
	lateNUL := append(bytes.Repeat([]byte("z"), binaryScanLimit+10), 0) // NUL past the prefix: text
	cases := map[string][]byte{
		"empty":       {},
		"short-text":  []byte("hello\n"),
		"text":        text,
		"short-bin":   {'a', 0, 'b'},
		"binary":      binary,
		"late-nul":    lateNUL,
		"exact-limit": bytes.Repeat([]byte("q"), binaryScanLimit),
		"oversize":    bytes.Repeat([]byte("o\n"), maxDiffBytes/2+1),
		"max-size":    bytes.Repeat([]byte("m"), maxDiffBytes),
	}
	for name, data := range cases {
		for _, chunk := range []int{1, 7, binaryScanLimit - 1, 32 * 1024, len(data) + 1} {
			if chunk == 1 && len(data) > 64*1024 {
				continue
			}
			in := NewInput(true)
			feed(in, data, chunk)
			if got, want := in.Binary(), IsBinary(data); got != want {
				t.Errorf("%s/%d: Binary %v, want %v", name, chunk, got, want)
			}
			if got, want := in.Oversize(), len(data) > maxDiffBytes; got != want {
				t.Errorf("%s/%d: Oversize %v, want %v", name, chunk, got, want)
			}
			b, ok := in.Text()
			wantText := !IsBinary(data) && len(data) <= maxDiffBytes
			if ok != wantText {
				t.Errorf("%s/%d: Text available %v, want %v", name, chunk, ok, wantText)
			}
			if ok && !bytes.Equal(b, data) {
				t.Errorf("%s/%d: retained text differs from the content", name, chunk)
			}
		}
	}
}

// TestInputRetentionIsBoundedByPayloadKind is the structural bound witness: as the
// payload grows, a binary side and an oversize text side retain no more than the
// classification prefix, a prefix-only side never more, and a diffable side never
// more than the text limit. Sizes are written, not declared, so nothing trusts a
// recorded size.
func TestInputRetentionIsBoundedByPayloadKind(t *testing.T) {
	chunk := bytes.Repeat([]byte("abcdefg\n"), 4096) // 32 KiB of text
	binChunk := bytes.Repeat([]byte{0, 1, 2, 3}, 8192)
	for _, total := range []int{maxDiffBytes + 1, 2 * maxDiffBytes, 4 * maxDiffBytes} {
		bin := NewInput(true)
		over := NewInput(true)
		prefixOnly := NewInput(false)
		maxCap := 0
		for written := 0; written < total; {
			n := min(len(chunk), total-written)
			_, _ = bin.Write(binChunk[:n])
			_, _ = over.Write(chunk[:n])
			_, _ = prefixOnly.Write(chunk[:n])
			written += n
			if cap(bin.buf) > binaryScanLimit || cap(prefixOnly.buf) > binaryScanLimit {
				t.Fatalf("total %d: binary or prefix-only side retained %d/%d bytes after %d written",
					total, cap(bin.buf), cap(prefixOnly.buf), written)
			}
			maxCap = max(maxCap, cap(over.buf))
		}
		if !bin.Binary() {
			t.Fatalf("total %d: binary payload not classified binary", total)
		}
		if !over.Oversize() || over.Binary() {
			t.Fatalf("total %d: oversize text classified binary=%v oversize=%v", total, over.Binary(), over.Oversize())
		}
		if cap(over.buf) > binaryScanLimit {
			t.Errorf("total %d: oversize side still retains %d bytes after the limit", total, cap(over.buf))
		}
		// The text limit bounds the transient retention (plus append growth slack),
		// independent of how far past it the payload goes.
		if maxCap > maxDiffBytes+maxDiffBytes/2 {
			t.Errorf("total %d: oversize side peaked at %d retained bytes", total, maxCap)
		}
	}
}
