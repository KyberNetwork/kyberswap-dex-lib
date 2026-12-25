package prop

import (
	"context"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ladder"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/titan"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolTracker struct {
	cfg          *Config
	ethrpcClient *ethrpc.Client
	titanClients []*rpc.Client
}

var _ = pooltrack.RegisterFactoryCE0(DexType, NewPoolTracker)

func NewPoolTracker(cfg *Config, ethrpcClient *ethrpc.Client) *PoolTracker {
	t := &PoolTracker{cfg: cfg, ethrpcClient: ethrpcClient}
	if cfg.usesTitan() {
		t.titanClients = titan.NewClients(cfg.Titan)
	}
	return t
}

// GetNewPoolState probes both directions in one KipseliPropLens call, which
// also returns the fresh balances. The sample grid is therefore sized from the
// previous cycle's ladders and reserves (already in p); the first cycle needs
// neither (decimals sweep). The pAMM variant overrides Titan's pushed
// state into that same call.
func (t *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	_ pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
		return p, err
	}

	var titanState titan.State
	if t.cfg.usesTitan() {
		titanState = titan.FetchState(ctx, t.titanClients, t.cfg.Titan.Timeout)
	}

	tokens := []common.Address{
		common.HexToAddress(p.Tokens[0].Address),
		common.HexToAddress(p.Tokens[1].Address),
	}
	amountsIn := samplePoints(p)

	snap, err := fetchSnapshot(ctx, t.ethrpcClient, common.HexToAddress(staticExtra.RouterAddress),
		t.cfg.dest(), tokens, amountsIn[:], titanState)
	if err != nil {
		return p, err
	}
	if snap.Quoter == (common.Address{}) {
		return p, ErrNoQuoter
	}

	var ladders [2][]ladder.Point
	for dir := range 2 {
		outs := snap.AmountsOut[dir]
		trimAtWalletCap(outs, snap.Balances[1-dir])
		t.applyBuffer(outs)
		ladders[dir] = ladder.CollectLadderU256(amountsIn[dir], outs)
	}

	// Without a fresh override the pAMM quoter reverts every quote, so the
	// ladders would be all zero.
	if t.cfg.usesTitan() && (len(titanState.Overrides) == 0 || allEmpty(ladders)) {
		logger.WithFields(logger.Fields{"dexId": t.cfg.DexID, "pool": p.Address}).
			Warn("all quotes returned 0 (price stale), skipping pool update")
		return p, nil
	}

	extraBytes, err := json.Marshal(Extra{
		Ladders:  ladders,
		SwapImpl: hexutil.Encode(snap.SwapImpl[:]),
	})
	if err != nil {
		return p, err
	}

	p.Extra = string(extraBytes)
	p.Reserves = ladder.ZeroUnquotedReserves(entity.PoolReserves{balStr(snap.Balances[0]), balStr(snap.Balances[1])}, ladders)
	p.BlockNumber = snap.BlockNumber.Uint64()
	p.Timestamp = time.Now().Unix()
	return p, nil
}

// samplePoints builds each direction's probe grid from the previous cycle's
// ladder and output-side reserve. The input side is left unbounded: probes
// past the venue's cap revert and are dropped, and the ladder tracks that edge.
func samplePoints(p entity.Pool) [2][]*uint256.Int {
	var points [2][]*uint256.Int
	for dir := range 2 {
		var prevOut *uint256.Int
		if 1-dir < len(p.Reserves) {
			prevOut, _ = uint256.FromDecimal(p.Reserves[1-dir]) // nil on a malformed reserve
		}
		points[dir], _ = ladder.SamplePointsU256(p, dir, nil, prevOut)
	}
	return points
}

// trimAtWalletCap zeroes every probe after the first whose output reached the
// wallet's tokenOut balance: SwapImpl caps quotes there, so the rest is a flat
// plateau the simulator would otherwise price as a real (terrible) rate.
func trimAtWalletCap(outs []*uint256.Int, walletBalanceOut *uint256.Int) {
	if walletBalanceOut == nil || walletBalanceOut.IsZero() {
		return
	}
	for j, out := range outs {
		if out != nil && !out.Lt(walletBalanceOut) {
			clear(outs[j+1:])
			return
		}
	}
}

func (t *PoolTracker) applyBuffer(results []*uint256.Int) {
	if t.cfg.Buffer <= 0 {
		return
	}
	buf := uint256.NewInt(uint64(t.cfg.Buffer))
	for _, r := range results {
		if r != nil {
			big256.MulDivDown(r, r, buf, big256.UBasisPoint)
		}
	}
}

func allEmpty(ladders [2][]ladder.Point) bool {
	return len(ladders[0]) == 0 && len(ladders[1]) == 0
}

func balStr(v *uint256.Int) string {
	if v == nil {
		return "0"
	}
	return v.Dec()
}
