package difftext

// Input is one diff side's streamed content, reduced to what the binary and size
// decisions need. It is an io.Writer: the caller streams every byte of the side
// through it (typically while a verifier hashes the same bytes), and Input keeps
//
//   - the binary-classification prefix — the first binaryScanLimit bytes, or all of a
//     shorter side — always, since IsBinary looks at nothing else; and
//   - the whole content only while it can still be diffed as text: retention stops,
//     and the bytes already kept beyond the prefix are released, once the side is
//     known to be binary or grows past maxDiffBytes, or never starts when the caller
//     says the text is not needed (the other side already settled the outcome).
//
// The bound is enforced on the bytes actually written, not on a recorded size, so a
// side that turns out longer than its manifest claims is still capped. Retained
// memory is at most maxDiffBytes per side (the existing text-size limit), and only
// binaryScanLimit for a binary or oversize side, however large the content.
type Input struct {
	buf        []byte
	n          int64
	retainText bool
	binary     bool // settled once the full prefix has been seen
}

// NewInput returns an empty side. retainText false keeps only the binary prefix,
// for a side whose text could no longer be rendered whatever it contains.
func NewInput(retainText bool) *Input { return &Input{retainText: retainText} }

// Write retains what the diff decisions need from p. It never fails.
func (in *Input) Write(p []byte) (int, error) {
	written := len(p)
	in.n += int64(written)
	// Fill the binary prefix first; it is kept whatever the outcome.
	if len(in.buf) < binaryScanLimit {
		take := min(binaryScanLimit-len(in.buf), len(p))
		in.buf = append(in.buf, p[:take]...)
		p = p[take:]
		if len(in.buf) == binaryScanLimit && IsBinary(in.buf) {
			in.binary = true
			in.dropText()
		}
	}
	if !in.retainText {
		return written, nil
	}
	if in.n > maxDiffBytes {
		// Past the text-size limit: this side can no longer be diffed as text.
		in.dropText()
		return written, nil
	}
	if need := len(in.buf) + len(p); need > cap(in.buf) {
		// Grow by doubling, capped at the text limit (need never exceeds it here), so
		// retaining a side up to the limit costs about twice the limit in total
		// allocation rather than append's long tail of small growth steps.
		grown := make([]byte, len(in.buf), min(max(2*cap(in.buf), need), maxDiffBytes))
		copy(grown, in.buf)
		in.buf = grown
	}
	in.buf = append(in.buf, p...)
	return written, nil
}

// dropText stops whole-content retention and releases any bytes kept beyond the
// binary prefix.
func (in *Input) dropText() {
	in.retainText = false
	if cap(in.buf) > binaryScanLimit {
		prefix := make([]byte, min(len(in.buf), binaryScanLimit))
		copy(prefix, in.buf)
		in.buf = prefix
	}
}

// Binary reports IsBinary of the whole content, decided from the retained prefix.
func (in *Input) Binary() bool {
	if len(in.buf) >= binaryScanLimit {
		return in.binary
	}
	return IsBinary(in.buf)
}

// Oversize reports whether the content exceeds the per-side size Unified will diff.
func (in *Input) Oversize() bool { return in.n > maxDiffBytes }

// Text returns the whole content for a text diff, or false when it was not retained:
// the side is binary, oversize, or the caller asked for the prefix only.
func (in *Input) Text() ([]byte, bool) {
	if !in.retainText || in.Binary() || in.Oversize() {
		return nil, false
	}
	return in.buf, true
}
