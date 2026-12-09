package quota

import "fmt"

// WarningLevel is how close an account is to its quota limit.
type WarningLevel int

const (
	// LevelOK is below 80%.
	LevelOK WarningLevel = iota
	// LevelWarn80 is 80% to below 90%: show the warning label.
	LevelWarn80
	// LevelWarn90 is 90% to below 100%: show the strong warning.
	LevelWarn90
	// LevelExceeded is 100%: roll to the next account.
	LevelExceeded
)

// String names the level.
func (l WarningLevel) String() string {
	switch l {
	case LevelWarn80:
		return "warn80"
	case LevelWarn90:
		return "warn90"
	case LevelExceeded:
		return "exceeded"
	default:
		return "ok"
	}
}

// LevelFor returns the warning level for a usage percent.
func LevelFor(percent float64) WarningLevel {
	switch {
	case percent >= 100:
		return LevelExceeded
	case percent >= 90:
		return LevelWarn90
	case percent >= 80:
		return LevelWarn80
	default:
		return LevelOK
	}
}

// Level returns this quota's warning level.
func (q Quota) Level() WarningLevel { return LevelFor(q.Percent()) }

// WarningMessage is the in-chat label shown above an AI reply when the
// answering account is at 80-90% quota.
func (q Quota) WarningMessage() string {
	switch q.Level() {
	case LevelWarn80, LevelWarn90:
		return fmt.Sprintf("Akun ini sisa %.0f%%, habis ini pindah otomatis ke akun berikutnya.", 100-q.Percent())
	case LevelExceeded:
		return "Kuota akun ini habis, pindah otomatis ke akun berikutnya."
	default:
		return ""
	}
}
