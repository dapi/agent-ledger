package cli

import (
	"fmt"
	"regexp"
	"strconv"
	"time"
)

var ageRe = regexp.MustCompile(`^(\d+)(mo|y|w|d)$`)

// Cutoff returns now minus an age. Ages are Go durations ("24h", "90m") or
// calendar units: "7d", "2w", "1mo", "1y". Months and years follow the
// calendar, so "1mo" from March 31 is the last day of February.
func Cutoff(age string, now time.Time) (time.Time, error) {
	if m := ageRe.FindStringSubmatch(age); m != nil {
		n, err := strconv.Atoi(m[1])
		if err != nil || n > 1000000 {
			return time.Time{}, fmt.Errorf("age out of range: %q", age)
		}
		switch m[2] {
		case "d":
			return now.AddDate(0, 0, -n), nil
		case "w":
			return now.AddDate(0, 0, -7*n), nil
		case "mo":
			return addMonths(now, -n), nil
		case "y":
			return addMonths(now, -12*n), nil
		}
	}
	d, err := time.ParseDuration(age)
	if err != nil || d < 0 {
		return time.Time{}, fmt.Errorf("invalid age %q: use e.g. 24h, 7d, 2w, 1mo, 1y", age)
	}
	return now.Add(-d), nil
}

// addMonths moves by calendar months, clamping to the last day of the month.
func addMonths(t time.Time, months int) time.Time {
	y, m, d := t.Date()
	first := time.Date(y, m+time.Month(months), 1, t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), t.Location())
	last := first.AddDate(0, 1, -1).Day()
	if d > last {
		d = last
	}
	return time.Date(first.Year(), first.Month(), d, t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), t.Location())
}
