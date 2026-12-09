package notify

import (
	"errors"
	"testing"
	"time"
)

// TestNormalizeQuiet: a quiet-hours window is checked and tidied before it is saved.
// Before, "24:00-08:00" or "22:00-22:00" were stored as typed and inQuiet silently
// treated them as "never quiet".
func TestNormalizeQuiet(t *testing.T) {
	ok := map[string]string{
		"":              "",
		"  ":            "",
		"22:00-08:00":   "22:00-08:00",
		" 9:00 - 17:30": "09:00-17:30",
		"22：00～08：00":   "22:00-08:00",
		"22:00–08:00":   "22:00-08:00",
		"22:00 to 7:05": "22:00-07:05",
		"00:00-23:59":   "00:00-23:59",
	}
	for in, want := range ok {
		got, err := NormalizeQuiet(in)
		if err != nil || got != want {
			t.Errorf("NormalizeQuiet(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	bad := map[string]error{
		"24:00-08:00":  ErrQuietFormat,
		"22:60-08:00":  ErrQuietFormat,
		"22-08":        ErrQuietFormat,
		"22:00":        ErrQuietFormat,
		"22:00-08:00x": ErrQuietFormat,
		"+1:00-08:00":  ErrQuietFormat,
		"220:0-08:00":  ErrQuietFormat,
		"22:00-22:00":  ErrQuietSame,
		"7:00-07:00":   ErrQuietSame,
	}
	for in, want := range bad {
		if got, err := NormalizeQuiet(in); !errors.Is(err, want) {
			t.Errorf("NormalizeQuiet(%q) = %q, %v; want %v", in, got, err, want)
		}
	}
}

// TestInQuietSameParser: inQuiet reads what NormalizeQuiet accepts (also stored values
// written before it existed) and nothing it rejects.
func TestInQuietSameParser(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2026, 12, 8, h, m, 0, 0, time.UTC) }
	cases := []struct {
		spec string
		t    time.Time
		want bool
	}{
		{"22:00-08:00", at(23, 0), true},
		{"22:00-08:00", at(8, 0), false},
		{"9:00-17:00", at(9, 0), true},
		{"9:00-17:00", at(17, 0), false},
		{"22：00～08：00", at(2, 0), true},
		{"24:00-08:00", at(2, 0), false},
		{"22:00-22:00", at(22, 0), false},
	}
	for _, c := range cases {
		if got := inQuiet(c.spec, c.t); got != c.want {
			t.Errorf("inQuiet(%q, %s) = %v, want %v", c.spec, c.t.Format("15:04"), got, c.want)
		}
	}
}
