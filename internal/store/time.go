package store

import (
	"database/sql/driver"
	"fmt"
	"time"
)

// TimeLayout is how timestamps are stored: UTC, fixed width, so that text
// order is time order.
const TimeLayout = "2006-01-02 15:04:05.000000Z"

// boundTimeLayout formats a time.Time handed to the driver: TimeLayout for a
// UTC time, and a form the schema rejects for any other.
const boundTimeLayout = "2006-01-02 15:04:05.000000Z07:00"

// FormatTime returns t in the stored form. It truncates to microseconds.
func FormatTime(t time.Time) string { return t.UTC().Format(TimeLayout) }

// Time is a nullable timestamp column. It is how timestamps are read and
// written; a zero Time is NULL.
type Time struct {
	Time  time.Time
	Valid bool
}

// TimeOf converts an optional time. A year the fixed-width form can't hold,
// which only a misread source value produces, is stored as NULL rather than
// failing the whole conversation.
func TimeOf(t *time.Time) Time {
	if t == nil {
		return Time{}
	}
	u := t.UTC().Truncate(time.Microsecond)
	if u.Year() < 0 || u.Year() > 9999 {
		return Time{}
	}
	return Time{Time: u, Valid: true}
}

// Now is the current time as a column value.
func Now() Time { return Time{Time: time.Now().UTC().Truncate(time.Microsecond), Valid: true} }

// String is the stored form, or "" for NULL.
func (t Time) String() string {
	if !t.Valid {
		return ""
	}
	return FormatTime(t.Time)
}

// Value implements driver.Valuer.
func (t Time) Value() (driver.Value, error) {
	if !t.Valid {
		return nil, nil
	}
	return FormatTime(t.Time), nil
}

// Scan implements sql.Scanner.
func (t *Time) Scan(v any) error {
	switch x := v.(type) {
	case nil:
		*t = Time{}
		return nil
	case string:
		parsed, err := time.Parse(TimeLayout, x)
		if err != nil {
			return fmt.Errorf("stored timestamp %q: %w", x, err)
		}
		*t = Time{Time: parsed, Valid: true}
		return nil
	}
	return fmt.Errorf("stored timestamp has type %T", v)
}
