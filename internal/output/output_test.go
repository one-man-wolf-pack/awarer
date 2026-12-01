package output

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"testing"
)

func TestJSON_Envelope(t *testing.T) {
	// Arrange
	var out, errBuf bytes.Buffer
	w := New(&out, &errBuf)

	// Act
	if err := w.JSON("status", map[string]any{"clean": true}); err != nil {
		t.Fatalf("JSON returned error: %v", err)
	}

	// Assert: stdout holds a valid, schema-versioned envelope; stderr is clean.
	if errBuf.Len() != 0 {
		t.Errorf("stderr = %q, want empty", errBuf.String())
	}
	var env struct {
		SchemaVersion int            `json:"schema_version"`
		Command       string         `json:"command"`
		Data          map[string]any `json:"data"`
	}
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		t.Fatalf("stdout is not valid json: %v\n%s", err, out.String())
	}
	if env.SchemaVersion != SchemaVersion {
		t.Errorf("schema_version = %d, want %d", env.SchemaVersion, SchemaVersion)
	}
	if env.Command != "status" {
		t.Errorf("command = %q, want %q", env.Command, "status")
	}
	if env.Data["clean"] != true {
		t.Errorf("data.clean = %v, want true", env.Data["clean"])
	}
}

// failWriter fails every write, simulating a closed stdout pipe.
type failWriter struct{}

func (failWriter) Write(p []byte) (int, error) { return 0, io.ErrClosedPipe }

// failAfterWriter succeeds for the first ok writes, then fails every write with a closed
// pipe. It models a pipe that breaks partway through a stream (e.g. the reader ran head).
type failAfterWriter struct {
	ok int
}

func (f *failAfterWriter) Write(p []byte) (int, error) {
	if f.ok > 0 {
		f.ok--
		return len(p), nil
	}
	return 0, io.ErrClosedPipe
}

// TestStreamJSON_ArrayErrStopsDrainOnBrokenSink proves the early-stop contract: once
// stdout breaks mid-array, a drain loop that consults JSONArrayWriter.Err stops pulling
// its size-proportional source instead of draining it to the end, and the document is left
// unterminated so it can never parse as a complete JSON result.
func TestStreamJSON_ArrayErrStopsDrainOnBrokenSink(t *testing.T) {
	// Arrange: the sink accepts the envelope prefix and a couple of elements, then breaks.
	sink := &failAfterWriter{ok: 6}
	var errBuf bytes.Buffer
	w := New(sink, &errBuf)

	const available = 1000
	pulled := 0

	// Act: the loop mirrors the CLI streamers — Add an element, then break on Err.
	err := w.StreamJSON("changes", func(o *JSONObjectWriter) error {
		o.Array("changes", func(arr *JSONArrayWriter) {
			for pulled < available {
				pulled++
				arr.Add(map[string]int{"n": pulled})
				if arr.Err() != nil {
					return
				}
			}
		})
		return nil
	})

	// Assert: StreamJSON reports no build/marshal error (the failure is a sink error), the
	// drain stopped far short of the whole source, and the retained write error surfaces.
	if err != nil {
		t.Fatalf("StreamJSON returned %v, want nil (sink error is retained on Err, not returned)", err)
	}
	if pulled >= available {
		t.Fatalf("drained %d of %d elements; want an early stop once the sink broke", pulled, available)
	}
	if w.Err() == nil {
		t.Fatal("w.Err() = nil, want the retained stdout write error")
	}
}

func TestErr_SurfacesStdoutWriteFailure(t *testing.T) {
	// Arrange: stdout is broken, stderr is fine.
	var errBuf bytes.Buffer
	w := New(failWriter{}, &errBuf)

	// Act
	w.Line("payload")

	// Assert: the write error is retained, not swallowed.
	if w.Err() == nil {
		t.Fatal("Err() = nil, want the stdout write error")
	}
}

func TestRaw_ByteForByte(t *testing.T) {
	tests := []struct {
		name string
		in   string
	}{
		{"no trailing newline", "a = 1"},
		{"single trailing newline", "a = 1\n"},
		{"multiple trailing newlines", "a = 1\n\n\n"},
		{"empty", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errBuf bytes.Buffer
			w := New(&out, &errBuf)

			w.Raw([]byte(tt.in))

			if out.String() != tt.in {
				t.Errorf("Raw wrote %q, want %q (byte for byte)", out.String(), tt.in)
			}
		})
	}
}

func TestRaw_SurfacesWriteFailure(t *testing.T) {
	var errBuf bytes.Buffer
	w := New(failWriter{}, &errBuf)

	w.Raw([]byte("payload"))

	if w.Err() == nil {
		t.Fatal("Err() = nil, want the stdout write error")
	}
}

func TestErr_NilOnSuccess(t *testing.T) {
	var out, errBuf bytes.Buffer
	w := New(&out, &errBuf)

	w.Line("payload")

	if err := w.Err(); err != nil {
		t.Errorf("Err() = %v, want nil", err)
	}
}

func TestStreamSeparation(t *testing.T) {
	// Arrange
	var out, errBuf bytes.Buffer
	w := New(&out, &errBuf)

	// Act
	w.Line("payload")
	w.Diagnostic("note")
	w.Error("boom")

	// Assert: payload only on stdout; diagnostics and errors only on stderr.
	if got := out.String(); got != "payload\n" {
		t.Errorf("stdout = %q, want %q", got, "payload\n")
	}
	if got := errBuf.String(); got != "note\nawa: boom\n" {
		t.Errorf("stderr = %q, want %q", got, "note\nawa: boom\n")
	}
}

// shortWriter accepts at most n bytes of each write and reports no error, the
// io.Writer contract violation a short write is.
type shortWriter struct {
	n   int
	got bytes.Buffer
}

func (s *shortWriter) Write(p []byte) (int, error) {
	if len(p) > s.n {
		p = p[:s.n]
	}
	s.got.Write(p)
	return len(p), nil
}

// halfWriter writes half of the first payload, then fails: a stream that broke after
// the document had started.
type halfWriter struct{ got bytes.Buffer }

func (h *halfWriter) Write(p []byte) (int, error) {
	if h.got.Len() > 0 {
		return 0, io.ErrClosedPipe
	}
	h.got.Write(p[:len(p)/2])
	return len(p) / 2, io.ErrClosedPipe
}

// TestShortPayloadWriteIsRetainedAsAnError: a write that accepts fewer bytes than
// given without an error is a lost payload, not a success, and Wrote distinguishes a
// partial stdout from an untouched one.
func TestShortPayloadWriteIsRetainedAsAnError(t *testing.T) {
	sw := &shortWriter{n: 3}
	w := New(sw, io.Discard)
	w.Line("hello")
	if !errors.Is(w.Err(), io.ErrShortWrite) {
		t.Fatalf("Err = %v, want io.ErrShortWrite", w.Err())
	}
	if !w.Wrote() || sw.got.String() != "hel" {
		t.Errorf("Wrote = %v, written %q; want the partial bytes recorded", w.Wrote(), sw.got.String())
	}
	w.Raw([]byte("more"))
	if sw.got.String() != "hel" {
		t.Errorf("a write after the failure reached stdout: %q", sw.got.String())
	}

	untouched := New(failWriter{}, io.Discard)
	if err := untouched.JSON("x", 1); err != nil {
		t.Fatal(err)
	}
	if untouched.Err() == nil || untouched.Wrote() {
		t.Errorf("failed-before-first-byte: Err = %v, Wrote = %v; want an error and nothing written", untouched.Err(), untouched.Wrote())
	}

	hw := &halfWriter{}
	partial := New(hw, io.Discard)
	if err := partial.JSON("x", map[string]int{"a": 1}); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(partial.Err(), io.ErrClosedPipe) || !partial.Wrote() {
		t.Errorf("partial document: Err = %v, Wrote = %v; want the failure and a started stdout", partial.Err(), partial.Wrote())
	}
}

// TestDeliveryKeepsTheFirstFailure: a Delivery reports a failed or short write, keeps
// the first one, and refuses later writes without touching the destination again.
func TestDeliveryKeepsTheFirstFailure(t *testing.T) {
	var ok bytes.Buffer
	d := NewDelivery(&ok)
	if _, err := io.WriteString(d, "fine\n"); err != nil || d.Err() != nil || ok.String() != "fine\n" {
		t.Fatalf("clean delivery: err %v, Err %v, got %q", err, d.Err(), ok.String())
	}

	sw := &shortWriter{n: 2}
	short := NewDelivery(sw)
	if _, err := io.WriteString(short, "abcd"); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("short write returned %v, want io.ErrShortWrite", err)
	}
	if _, err := io.WriteString(short, "efgh"); !errors.Is(err, io.ErrShortWrite) || sw.got.String() != "ab" {
		t.Errorf("after failure: err %v, destination %q; want the first failure and no further bytes", err, sw.got.String())
	}
	if !errors.Is(short.Err(), io.ErrShortWrite) {
		t.Errorf("Err = %v", short.Err())
	}

	failed := NewDelivery(failWriter{})
	_, _ = io.WriteString(failed, "x")
	if !errors.Is(failed.Err(), io.ErrClosedPipe) {
		t.Errorf("Err = %v, want the destination's error", failed.Err())
	}
}
