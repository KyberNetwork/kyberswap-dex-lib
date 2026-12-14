package everlongflamm

import "github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"

// everlongHook1214 is the EverlongHook build of the generation deployed from 14 Dec 2026, as familyOf hashes it:
// keccak256 of its runtime code with its 33 immutable words zeroed. It was computed over the deploy profile's
// artifact of the protocol's gate build of that generation (solc 0.8.35, via-IR, optimizer runs 100; 24,535 bytes),
// whose immutables solc leaves zero. The runtime ends in its metadata hash, which follows every source of its
// compilation, so a later ship build may hash otherwise: re-derive it from the kept ship build's artifact, or from a
// deployed hook's code with these ranges zeroed, before its cells are set.
const everlongHook1214 = "0xd4a9806614100b444ac691d180cadcdeee0858709abb2bdc4f769d1e5cd5450d"

// everlongHook1214Immutables are its immutable words, [offset, length] in its runtime code.
var everlongHook1214Immutables = [][2]int{
	{609, 32}, {895, 32}, {1346, 32}, {1594, 32}, {2311, 32}, {2352, 32}, {2478, 32}, {2594, 32}, {2877, 32},
	{3173, 32}, {4501, 32}, {4758, 32}, {4850, 32}, {5085, 32}, {5241, 32}, {5431, 32}, {5659, 32}, {5929, 32},
	{6543, 32}, {6763, 32}, {8851, 32}, {9240, 32}, {9609, 32}, {11161, 32}, {11262, 32}, {11300, 32}, {11799, 32},
	{12056, 32}, {12089, 32}, {12880, 32}, {14360, 32}, {15134, 32}, {18945, 32},
}

// pendingFamilies are hook builds this source knows by their code and has measured no fill of. Their pools are
// recognised, so the tracker logs them as a known build without figures rather than as an unknown one, and none of
// their pairs is routed until their cells are measured: a cell at gasNotMeasured is no cell (cellsOf, secondOf), and a
// pair with no cell for a live venue's kind is not routed (charges). Once a fork run measures the build's fills, the
// gas table's generator writes the family into gasFamilies and its cells into gasCells and gasSecondFills, and its
// entries here go.
var pendingFamilies = []HookFamily{
	{Name: "everlong-hook", CodeHash: everlongHook1214, Shape: shapeEverlong, Immutables: everlongHook1214Immutables},
}

// gasNotMeasured is a pending cell's gas: no fill measured it. It is never charged: cellsOf and secondOf skip it.
const gasNotMeasured int64 = -1

// pendingCells and pendingSecondFills are what a fork run must measure of each pending build: on each chain, each
// venue kind the chain routes (chainKinds) and each side, every path the measured builds' tables hold (a sale paid from
// custody, by a withdrawal, a first borrow or an owing borrow; a buy from custody, with a repay, or with a repay and a
// venue's payout), and the second-fill charge. Each stands at gasNotMeasured until measured.
var pendingCells, pendingSecondFills = pendingPlan(everlongHook1214)

// pendingPaths are the paths of each side the measured builds' tables hold.
var pendingPaths = []struct {
	sale bool
	path uint8
}{
	{true, 0}, {true, pathOut}, {true, pathOut | pathFirst}, {true, pathOut | pathOwing},
	{false, 0}, {false, pathRepay}, {false, pathOut | pathRepay},
}

// pendingPlan is a pending build's cells and second-fill charges, every one at gasNotMeasured, on the chains that
// route venue kinds (chainKinds), in the order of pendingChains.
func pendingPlan(family string) ([]gasCell, []gasSecondFill) {
	var cells []gasCell
	var seconds []gasSecondFill
	for _, chain := range pendingChains {
		for _, kind := range chainKinds[chain] {
			for _, p := range pendingPaths {
				cells = append(cells, gasCell{family, chain, kind, p.sale, p.path, gasNotMeasured})
			}
			for _, sale := range []bool{true, false} {
				seconds = append(seconds, gasSecondFill{family, chain, kind, sale, gasNotMeasured})
			}
		}
	}
	return cells, seconds
}

// pendingChains are the chains a pending build's cells are planned on, in a fixed order.
var pendingChains = []valueobject.ChainID{valueobject.ChainIDEthereum, valueobject.ChainIDBase, valueobject.ChainIDBSC}
