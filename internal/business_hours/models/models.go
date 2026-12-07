// Package models contains the data models for the businesshours package.
package models

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jmoiron/sqlx/types"
	"github.com/volatiletech/null/v9"
)

// BusinessHours represents the business in the database.
type BusinessHours struct {
	ID           int            `db:"id" json:"id"`
	CreatedAt    time.Time      `db:"created_at" json:"created_at"`
	UpdatedAt    time.Time      `db:"updated_at" json:"updated_at"`
	Name         string         `db:"name" json:"name"`
	Description  null.String    `db:"description" json:"description"`
	IsAlwaysOpen bool           `db:"is_always_open" json:"is_always_open"`
	Holidays     types.JSONText `db:"holidays" json:"holidays"`
	Hours        types.JSONText `db:"hours" json:"hours"`
}

// WorkingHours represents the working hours for a specific day.
type WorkingHours struct {
	Open         string `json:"open"`
	Close        string `json:"close"`
}

// Holiday represents a holiday.
type Holiday struct {
	Name string `json:"name"`
	Date string `json:"date"`
}

// IsOpen reports whether the business is open at t in the given time zone. A day whose close
// time is earlier than its open time runs past midnight.
func (b BusinessHours) IsOpen(t time.Time, timezone string) (bool, error) {
	if b.IsAlwaysOpen {
		return true, nil
	}
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return false, fmt.Errorf("invalid time zone %q: %w", timezone, err)
	}
	var hours map[string]WorkingHours
	if err := json.Unmarshal(b.Hours, &hours); err != nil {
		return false, fmt.Errorf("invalid working hours: %w", err)
	}
	var holidays []Holiday
	// The column defaults to an empty object.
	if h := strings.TrimSpace(string(b.Holidays)); h != "" && h != "{}" && h != "null" {
		if err := json.Unmarshal(b.Holidays, &holidays); err != nil {
			return false, fmt.Errorf("invalid holidays: %w", err)
		}
	}
	isHoliday := func(day time.Time) bool {
		date := day.Format(time.DateOnly)
		for _, h := range holidays {
			if h.Date == date {
				return true
			}
		}
		return false
	}
	// openOn returns the open window of day, if it is a working day.
	openOn := func(day time.Time) (time.Time, time.Time, bool) {
		wh, ok := hours[day.Weekday().String()]
		if !ok || isHoliday(day) {
			return time.Time{}, time.Time{}, false
		}
		open, err1 := clockOn(day, wh.Open, loc)
		closeAt, err2 := clockOn(day, wh.Close, loc)
		if err1 != nil || err2 != nil {
			return time.Time{}, time.Time{}, false
		}
		if !closeAt.After(open) {
			closeAt = closeAt.AddDate(0, 0, 1)
		}
		return open, closeAt, true
	}
	now := t.In(loc)
	// Today's window, or yesterday's if it runs past midnight.
	for _, day := range []time.Time{now, now.AddDate(0, 0, -1)} {
		if open, closeAt, ok := openOn(day); ok && !now.Before(open) && now.Before(closeAt) {
			return true, nil
		}
	}
	return false, nil
}

// clockOn returns the "HH:MM" time on day's date in loc.
func clockOn(day time.Time, clock string, loc *time.Location) (time.Time, error) {
	c, err := time.Parse("15:04", clock)
	if err != nil {
		return time.Time{}, err
	}
	return time.Date(day.Year(), day.Month(), day.Day(), c.Hour(), c.Minute(), 0, 0, loc), nil
}
