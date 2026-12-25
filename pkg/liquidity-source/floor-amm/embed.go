package flooramm

import _ "embed"

// abis/FloorAmm.json: the launch lookups (`launchCount`, `launchToken`, `launchQuote`) and the registry's
// `quoteEntry(quote)`.
//
//go:embed abis/FloorAmm.json
var floorAmmJson []byte

// abis/FloorAmmViewsV2.json is the book views' ABI as forge prints it; the tracker reads `launchBook(id)`.
//
//go:embed abis/FloorAmmViewsV2.json
var floorAmmViewsV2Json []byte
