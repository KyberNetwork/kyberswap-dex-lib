package integral

import (
	"context"
	_ "embed"
	"fmt"
	"math/big"
	"strconv"

	"github.com/KyberNetwork/int256"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	tickspkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3/ticks"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/ephemeral"
)

//go:generate go run github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/ephemeral/contracts AlgebraIntegralLens abis/lens.json
//go:embed abis/lens.json
var lensJSON []byte

// lens is AlgebraIntegralLens, built from pkg/util/ephemeral/contracts/algebra/integral.
var lens = ephemeral.MustLoad("AlgebraIntegralLens", lensJSON)

// snapshot is what getSnapshot returns, one field per output in the ABI's order.
type snapshot struct {
	TickSpacing  int
	SqrtPriceX96 *uint256.Int
	Tick         int
	Liquidity    *uint256.Int
	BlockNumber  *uint256.Int
	NextTick     int
	Done         bool
	Ticks        []struct {
		Tick           int
		LiquidityNet   *int256.Int
		LiquidityGross *uint256.Int
	}
}

// lensStartTick is TickMath.MIN_TICK, the sentinel the pool's tick list starts from.
const lensStartTick = -887272

// lensSnapshot is a pool's state and every initialized tick, read by the lens at one block.
type lensSnapshot struct {
	block        uint64
	sqrtPriceX96 *uint256.Int
	tick         int
	liquidity    *uint256.Int
	ticks        []tickspkg.Tick
}

// snapshot reads the pool at block (nil for the latest) through the lens, paging along the tick
// list when it does not fit one call, and checks the ticks against the pool's liquidity.
func (d *PoolTracker) snapshot(ctx context.Context, address string, block *big.Int) (*lensSnapshot, error) {
	pool := common.HexToAddress(address)
	var s lensSnapshot

	pin, err := ephemeral.Pin(ctx, d.EthrpcClient.GetETHClient(), block)
	if err != nil {
		return nil, fmt.Errorf("lens snapshot of %s: %w", address, err)
	}
	// The pages share the gas a refusal for size settles on.
	readGas := ephemeral.NewReadGas(ctx, d.EthrpcClient.GetETHClient(), d.config.LensGas)
	read, err := ephemeral.Scan(ctx, lensStartTick, pin,
		func(ctx context.Context, start int, block *big.Int) (ephemeral.Page[int], error) {
			var out snapshot
			err := readGas.Call(ctx, d.EthrpcClient.GetETHClient(), lens, &out, block,
				pool, start)
			if err != nil {
				return ephemeral.Page[int]{}, err
			}
			if s.liquidity == nil { // the first page
				s.sqrtPriceX96 = out.SqrtPriceX96
				s.tick = out.Tick
				s.liquidity = out.Liquidity
			}
			for _, pt := range out.Ticks {
				s.ticks = append(s.ticks, tickspkg.Tick{
					TickIdx:        pt.Tick,
					LiquidityGross: pt.LiquidityGross,
					LiquidityNet:   pt.LiquidityNet,
				})
			}
			return ephemeral.Page[int]{Block: out.BlockNumber.Uint64(), Next: out.NextTick,
				Done: out.Done}, nil
		})
	if err != nil {
		return nil, fmt.Errorf("lens snapshot of %s: %w", address, err)
	}
	s.block = read

	checked := make([]ephemeral.Tick, len(s.ticks))
	for i, tk := range s.ticks {
		checked[i] = ephemeral.Tick{Index: tk.TickIdx, LiquidityNet: tk.LiquidityNet, LiquidityGross: tk.LiquidityGross}
	}
	if err := ephemeral.CheckTicks(checked, s.tick, s.liquidity); err != nil {
		return nil, fmt.Errorf("lens snapshot of %s at block %d: %w", address, s.block, err)
	}

	return &s, nil
}

// hasState reports whether a tracker has given the pool its state. Only a tracker writes its
// liquidity, 0 included; the pool factory writes no Extra at all.
func hasState(p entity.Pool) bool {
	var extra struct {
		Liquidity json.RawMessage `json:"liq"`
	}
	return len(p.Extra) > 0 && json.Unmarshal([]byte(p.Extra), &extra) == nil &&
		len(extra.Liquidity) > 0 && string(extra.Liquidity) != "null"
}

// withoutState drops the state of p its logs built, its liquidity and ticks, keeping the rest of
// the Extra, the plugin's timepoints and fee config among it, and records that a lens snapshot must
// reach due: p is then a pool without state, which the next update reads whole.
func withoutState(p entity.Pool, due uint64) entity.Pool {
	extra := map[string]json.RawMessage{}
	_ = json.Unmarshal([]byte(p.Extra), &extra)
	delete(extra, "liq")
	delete(extra, "ticks")
	extra["lensDue"] = json.RawMessage(strconv.FormatUint(max(tickspkg.LensDue(p), due), 10))
	if b, err := json.Marshal(extra); err == nil {
		p.Extra = string(b)
	}
	return p
}
