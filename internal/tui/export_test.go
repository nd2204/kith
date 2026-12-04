package tui

// Refresh is what Run's timer sends every few seconds; JoinPoll what it
// sends every two seconds while a join waits for approval. A model from
// New starts no timer: tests send these themselves.
var (
	Refresh  = refresh{}
	JoinPoll = joinPoll{}
)
