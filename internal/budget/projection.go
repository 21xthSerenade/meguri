package budget

import "time"

// ProjectedMonthEnd linearly projects the month's spend from what has
// been spent so far: spent / elapsed-days * days-in-month. Early in the
// month the projection is rough; the UI shows it as an estimate, never
// as a promise.
func ProjectedMonthEnd(spent float64, now time.Time) float64 {
	day := now.Day()
	daysInMonth := time.Date(now.Year(), now.Month()+1, 0, 0, 0, 0, 0, now.Location()).Day()
	if day <= 0 || daysInMonth <= 0 {
		return spent
	}
	return spent / float64(day) * float64(daysInMonth)
}

// DaysLeft returns whole days left in the month.
func DaysLeft(now time.Time) int {
	daysInMonth := time.Date(now.Year(), now.Month()+1, 0, 0, 0, 0, 0, now.Location()).Day()
	left := daysInMonth - now.Day()
	if left < 0 {
		return 0
	}
	return left
}
