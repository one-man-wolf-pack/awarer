package config

import (
	"strings"
	"testing"
	"time"
)

func TestParseByteSize(t *testing.T) {
	tests := []struct {
		in      string
		want    int64
		wantErr bool
	}{
		{"50MiB", 50 * miB, false},
		{"100MiB", 100 * miB, false},
		{"1KiB", kiB, false},
		{"2GiB", 2 * giB, false},
		{"1TiB", tiB, false},
		{"1024B", 1024, false},
		{"1024", 1024, false},
		{" 50MiB ", 50 * miB, false},
		{"", 0, true},
		{"-5MiB", 0, true},
		{"5GB", 0, true},           // decimal units are not supported
		{"abc", 0, true},           // not a number
		{"MiB", 0, true},           // missing number
		{"8388609TiB", 0, true},    // overflows int64 when scaled
		{"9999999999GiB", 0, true}, // overflows int64 when scaled
	}
	for _, tt := range tests {
		got, err := ParseByteSize(tt.in)
		if tt.wantErr {
			if err == nil {
				t.Errorf("ParseByteSize(%q) = %d, want error", tt.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseByteSize(%q) unexpected error: %v", tt.in, err)
			continue
		}
		if int64(got) != tt.want {
			t.Errorf("ParseByteSize(%q) = %d, want %d", tt.in, int64(got), tt.want)
		}
	}
}

func TestByteSizeString(t *testing.T) {
	tests := []struct {
		in   ByteSize
		want string
	}{
		{50 * miB, "50MiB"},
		{100 * miB, "100MiB"},
		{kiB, "1KiB"},
		{0, "0B"},
		{1, "1B"},
		{1023, "1023B"},
	}
	for _, tt := range tests {
		if got := tt.in.String(); got != tt.want {
			t.Errorf("ByteSize(%d).String() = %q, want %q", int64(tt.in), got, tt.want)
		}
	}
}

func TestByteSizeRoundTrip(t *testing.T) {
	for _, s := range []string{"50MiB", "100MiB", "1KiB", "2GiB"} {
		bs, err := ParseByteSize(s)
		if err != nil {
			t.Fatalf("ParseByteSize(%q): %v", s, err)
		}
		if got := bs.String(); got != s {
			t.Errorf("round trip %q -> %q", s, got)
		}
	}
}

func TestParseByteThreshold(t *testing.T) {
	tests := []struct {
		in   string
		want ByteThreshold
	}{
		{"off", ThresholdOff()},
		{" off ", ThresholdOff()},
		{"1GiB", ThresholdAt(giB)},
		{"512MiB", ThresholdAt(512 * miB)},
		{"1", ThresholdAt(1)},
	}
	for _, tt := range tests {
		got, err := ParseByteThreshold(tt.in)
		if err != nil {
			t.Fatalf("ParseByteThreshold(%q): %v", tt.in, err)
		}
		if got != tt.want {
			t.Errorf("ParseByteThreshold(%q) = %v, want %v", tt.in, got, tt.want)
		}
		if again, err := ParseByteThreshold(got.String()); err != nil || again != got {
			t.Errorf("round trip %q -> %q -> %v, %v", tt.in, got.String(), again, err)
		}
	}
	// Zero is neither "off" nor "always": the disabled state has its own spelling.
	for _, bad := range []string{"0", "0B", "-1GiB", "", "Off", "none", "1GB"} {
		if _, err := ParseByteThreshold(bad); err == nil {
			t.Errorf("ParseByteThreshold(%q) should fail", bad)
		}
	}
	if ThresholdOff().Enabled() || ThresholdOff() == ThresholdAt(0) {
		t.Error("off must be a distinct, disabled state")
	}
}

func TestParseDuration(t *testing.T) {
	tests := []struct {
		in      string
		want    time.Duration
		wantErr bool
	}{
		{"7d", 7 * 24 * time.Hour, false},
		{"14d", 14 * 24 * time.Hour, false},
		{"12h", 12 * time.Hour, false},
		{"30m", 30 * time.Minute, false},
		{"45s", 45 * time.Second, false},
		{"", 0, true},
		{"7", 0, true}, // no unit
		{"-3d", 0, true},
		{"3y", 0, true}, // unknown unit
		{"abc", 0, true},
		{"106752d", 0, true}, // overflows int64 nanoseconds when scaled
	}
	for _, tt := range tests {
		got, err := ParseDuration(tt.in)
		if tt.wantErr {
			if err == nil {
				t.Errorf("ParseDuration(%q) = %v, want error", tt.in, time.Duration(got))
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseDuration(%q) unexpected error: %v", tt.in, err)
			continue
		}
		if time.Duration(got) != tt.want {
			t.Errorf("ParseDuration(%q) = %v, want %v", tt.in, time.Duration(got), tt.want)
		}
	}
}

func TestDurationString(t *testing.T) {
	for _, s := range []string{"7d", "14d", "12h", "30m", "45s"} {
		d, err := ParseDuration(s)
		if err != nil {
			t.Fatalf("ParseDuration(%q): %v", s, err)
		}
		if got := d.String(); got != s {
			t.Errorf("round trip %q -> %q", s, got)
		}
	}
}

func TestParseEnums(t *testing.T) {
	if m, err := ParseTrustMode("strict"); err != nil || m != TrustStrict {
		t.Errorf("ParseTrustMode(strict) = %v, %v", m, err)
	}
	if _, err := ParseTrustMode("paranoid"); err == nil {
		t.Error("ParseTrustMode(paranoid) should error")
	}
	if p, err := ParseLargeFilePolicy("hash-only"); err != nil || p != LargeFileHashOnly {
		t.Errorf("ParseLargeFilePolicy(hash-only) = %v, %v", p, err)
	}
	if _, err := ParseLargeFilePolicy("ignore"); err == nil {
		t.Error("ParseLargeFilePolicy(ignore) should error")
	}
}

func TestEnumStringRoundTrip(t *testing.T) {
	for _, s := range []string{"normal", "strict", "fast"} {
		m, err := ParseTrustMode(s)
		if err != nil || m.String() != s {
			t.Errorf("trust mode round trip %q -> %q (%v)", s, m.String(), err)
		}
	}
	for _, s := range []string{"hash-only", "store", "skip"} {
		p, err := ParseLargeFilePolicy(s)
		if err != nil || p.String() != s {
			t.Errorf("large file policy round trip %q -> %q (%v)", s, p.String(), err)
		}
	}
}

// A rejected duration names the whole input and the accepted shape — never the
// fragment strconv saw after a suffix was stripped ("bogu" for "bogus").
func TestParseDurationRejectionNamesInputAndShape(t *testing.T) {
	for _, in := range []string{"bogus", "bogusd", "5x", "7", "1.5h"} {
		_, err := ParseDuration(in)
		if err == nil {
			t.Fatalf("ParseDuration(%q) accepted", in)
		}
		msg := err.Error()
		if !strings.Contains(msg, `invalid duration "`+in+`"`) || !strings.Contains(msg, `such as "7d" or "30s"`) || strings.Contains(msg, "strconv") {
			t.Errorf("ParseDuration(%q) = %q", in, msg)
		}
	}
	if _, err := ParseDuration("99999999999999999999d"); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("overflow = %v, want too large", err)
	}
	if _, err := ParseDuration("-99999999999999999999d"); err == nil || !strings.Contains(err.Error(), "must not be negative") {
		t.Errorf("negative overflow = %v, want must not be negative", err)
	}
	if d, err := ParseDuration("30s"); err != nil || d.Duration() != 30*time.Second {
		t.Errorf("30s = %v, %v", d, err)
	}
}
