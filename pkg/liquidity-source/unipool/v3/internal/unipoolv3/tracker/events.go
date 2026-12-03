package tracker

// eventSig is one event of the deployed pair's ABI (events_gen.go).
type eventSig struct {
	name      string
	signature string
	topic0    Hash
}

// tickSource is where one tick-naming event carries its tick: topic index topic (> 0), else data word word; the
// value is a TickId (tick in its top 24 bits) when tickID, else an int24.
type tickSource struct {
	event  string
	topic0 Hash
	topic  int
	word   int
	tickID bool
}
