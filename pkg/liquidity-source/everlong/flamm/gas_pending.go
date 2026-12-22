package everlongflamm

// pendingFamilies, pendingCells, and pendingSecondFills hold any hook builds known by their code whose gas tables have
// not yet been populated by the generator. Empty when every known build has measured tables; cellsOf and secondOf skip
// any non-positive figure.
var (
	pendingFamilies    []HookFamily
	pendingCells       []gasCell
	pendingSecondFills []gasSecondFill
)
