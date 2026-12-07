package models

import (
	"testing"
	"time"
)

func TestIsOpen(t *testing.T) {
	bh := BusinessHours{
		Hours:    []byte(`{"Monday":{"open":"09:00","close":"18:00"},"Friday":{"open":"22:00","close":"06:00"}}`),
		Holidays: []byte(`[{"name":"Fiesta","date":"2026-12-14"}]`),
	}
	madrid, _ := time.LoadLocation("Europe/Madrid")
	at := func(s string) time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04", s, madrid)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, tt := range []struct {
		when string
		want bool
	}{
		{"2026-12-07 10:00", true},  // Monday, open.
		{"2026-12-07 08:59", false}, // Before opening.
		{"2026-12-07 18:00", false}, // Closing time.
		{"2026-12-08 10:00", false}, // Tuesday is not a working day.
		{"2026-12-14 10:00", false}, // Holiday.
		{"2026-12-11 23:00", true},  // Friday night shift.
		{"2026-12-12 05:30", true},  // ...until Saturday morning.
		{"2026-12-12 06:00", false},
	} {
		got, err := bh.IsOpen(at(tt.when), "Europe/Madrid")
		if err != nil || got != tt.want {
			t.Errorf("IsOpen(%s) = %v, %v; want %v", tt.when, got, err, tt.want)
		}
	}
	// The time zone of the business, not of the caller, decides.
	if open, _ := bh.IsOpen(at("2026-12-07 10:00").UTC(), "Europe/Madrid"); !open {
		t.Error("a UTC time should be read in the business time zone")
	}
	empty := BusinessHours{Hours: bh.Hours, Holidays: []byte(`{}`)}
	if open, err := empty.IsOpen(at("2026-12-07 10:00"), "Europe/Madrid"); err != nil || !open {
		t.Errorf("holidays stored as an empty object: open=%v err=%v", open, err)
	}
	if open, _ := (BusinessHours{IsAlwaysOpen: true}).IsOpen(time.Now(), ""); !open {
		t.Error("always open")
	}
	if _, err := bh.IsOpen(time.Now(), "Nowhere/Land"); err == nil {
		t.Error("expected an error for an unknown time zone")
	}
}
