package run

import (
	"errors"
	"io"
	"os"
)

// liveSink delivers one stream of a running command to its display destination
// and, when output is captured, to the capture sink. The two are independent: a
// display that stops accepting bytes never stops capture, and a failed capture
// never stops the display. Each failure is kept for the run to report afterwards,
// and later bytes skip the destination that failed. Only when no destination is
// left does Write fail, so the copy from the child stops as it would for any dead
// sink. A short write is a failure, never a silent loss.
//
// The process copies each stream on its own goroutine, so one liveSink is written
// by one goroutine, and its errors are read only after the runner returns.
type liveSink struct {
	display    io.Writer
	capture    io.Writer
	displayErr error
	captureErr error
}

func (s *liveSink) Write(p []byte) (int, error) {
	if s.displayErr == nil {
		s.displayErr = writeAll(s.display, p)
	}
	if s.capture != nil && s.captureErr == nil {
		s.captureErr = writeAll(s.capture, p)
	}
	if s.displayErr != nil && (s.capture == nil || s.captureErr != nil) {
		if s.captureErr != nil {
			return 0, s.captureErr
		}
		return 0, s.displayErr
	}
	return len(p), nil
}

// writeAll writes p once, treating a write that accepted fewer bytes than given
// without an error as io.ErrShortWrite.
func writeAll(w io.Writer, p []byte) error {
	n, err := w.Write(p)
	if err == nil && n < len(p) {
		err = io.ErrShortWrite
	}
	return err
}

// newLiveSink returns the writer the runner streams one child stream to, and the
// liveSink observing it. Uncaptured output to an open file is handed to the child
// as that descriptor — awa writes none of those bytes, so there is no awa-owned
// write to observe, and a terminal stays a terminal for the child. Every other
// destination goes through a liveSink.
func newLiveSink(display, capture io.Writer) (io.Writer, *liveSink) {
	if capture == nil {
		if f, ok := display.(*os.File); ok {
			return f, nil
		}
	}
	s := &liveSink{display: display, capture: capture}
	return s, s
}

// displayErr is the first live display failure of either stream, stdout first.
func displayErr(sinks ...*liveSink) error {
	for _, s := range sinks {
		if s != nil && s.displayErr != nil {
			return s.displayErr
		}
	}
	return nil
}

// echoesDisplayFailure reports whether err is a runner's report of a display
// failure one of the sinks already kept.
func echoesDisplayFailure(err error, sinks ...*liveSink) bool {
	for _, s := range sinks {
		if s != nil && s.displayErr != nil && errors.Is(err, s.displayErr) {
			return true
		}
	}
	return false
}

// captureErr is the first capture failure of either stream, stdout first.
func captureErr(sinks ...*liveSink) error {
	for _, s := range sinks {
		if s != nil && s.captureErr != nil {
			return s.captureErr
		}
	}
	return nil
}
