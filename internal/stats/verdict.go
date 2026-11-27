package stats

// Verdict values.
const (
	Helps        = "helps"
	Hurts        = "hurts"
	Equivalent   = "equivalent"
	Inconclusive = "inconclusive"
)

// Verdict classifies a paired delta (treatment minus baseline) from its 95%
// and 90% confidence intervals. It returns Helps when the 95% interval lies
// above 0, Hurts when it lies below 0, and Equivalent when the 90% interval
// lies strictly inside (-margin, +margin), which is the TOST equivalence
// test at alpha 0.05. Anything else is Inconclusive.
func Verdict(lo95, hi95, lo90, hi90, margin float64) string {
	switch {
	case lo95 > 0:
		return Helps
	case hi95 < 0:
		return Hurts
	case margin > 0 && lo90 > -margin && hi90 < margin:
		return Equivalent
	default:
		return Inconclusive
	}
}
