package store

// Cause of a run: the cycle of work it belongs to. The values are stored and shown as they are.
const (
	CauseFirst    = "premiere"  // first realisation, before any return or change request
	CauseReviewer = "relecteur" // fix after a return of the Reviewer
	CauseTester   = "testeur"   // fix after a return of the Tester
	CauseCI       = "ci"        // fix after a CI failure
	CauseConflict = "conflit"   // fix after a conflict with the main branch
	// CauseEarlyConflict has the same value as ReturnEarlyConflict: tokens by cause files a return under its origin.
	CauseEarlyConflict = "conflit anticipé" // integration of the main branch before the review or the acceptance test
	// CauseDiscussion has the same value as ReturnDiscussion.
	CauseDiscussion = "discussion"   // fix after unresolved discussion threads on the pull request
	CauseUser       = "utilisateur"  // fix after the user sent the ticket back to the Developer
	CauseChange     = "modification" // part of the specification redone at the request of the user
	CauseNoTicket   = "hors ticket"  // run of a project (scout, auditor)
	CauseUnknown    = "inconnue"     // run recorded before causes, or of a ticket whose cycle is not known
)

// Motive of a launch: why the run started at that moment. It never changes the cause.
const (
	MotiveNormal   = "normal"   // the ticket reached the agent in the ordinary course
	MotiveQuestion = "question" // after the answer to a question of the agent
	MotiveRetry    = "relance"  // after a failure, automatically or by « Relancer »
	MotiveResume   = "reprise"  // after a quota, a stop of Newton or a session resume refused by the CLI
	MotiveUnknown  = "inconnu"
)
