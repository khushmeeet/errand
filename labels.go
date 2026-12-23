package main

import "time"

// day gives the calendar date of a moment, in the moment's own zone. It is held as
// midnight UTC, where every day has 24 hours, so a clock change can't shift a count.
func day(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func daysFrom(today, d time.Time) int {
	return int(d.Sub(today) / (24 * time.Hour))
}

// dueLabel names a due date as seen from today. Both are given by day.
func dueLabel(due, today time.Time) string {
	switch n := daysFrom(today, due); {
	case n < 0:
		return "Overdue · " + dayName(due, today)
	case n == 0:
		return "Today"
	case n == 1:
		return "Tomorrow"
	}
	return dayName(due, today)
}

func doneLabel(done, today time.Time) string {
	return "Done " + dayName(done, today)
}

func dayName(d, today time.Time) string {
	switch n := daysFrom(today, d); {
	case n == 0:
		return "today"
	case n == -1:
		return "yesterday"
	case n > -7 && n < 7:
		return d.Format("Mon")
	case d.Year() != today.Year():
		return d.Format("Jan 2, 2006")
	}
	return d.Format("Jan 2")
}
