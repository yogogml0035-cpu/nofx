package faultinject

import "log"

// standInReplacement visits the three E18 boundaries in order. Production
// builds must run through all three and return; test builds stop at the
// configured point.
func standInReplacement(log *log.Logger) string {
	log.Printf("reached %s", PointBeforeCancel)
	BeforeCancelOld()
	log.Printf("reached %s", PointAfterCancelBeforeNew)
	AfterCancelOldBeforeNew()
	log.Printf("reached %s", PointAfterNewActive)
	AfterNewActive()
	return "done"
}
