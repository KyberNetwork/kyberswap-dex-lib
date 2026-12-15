package clearv2

import (
	"context"
	"math/big"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
)

type PoolTracker struct {
	config       *Config
	ethrpcClient *ethrpc.Client
}

var _ = pooltrack.RegisterFactoryCE(DexType, NewPoolTracker)

func NewPoolTracker(config *Config, ethrpcClient *ethrpc.Client) (*PoolTracker, error) {
	return &PoolTracker{config: config, ethrpcClient: ethrpcClient}, nil
}

type oracleConfig struct {
	Enabled             bool
	AssetDecimals       uint8
	OracleDecimals      uint8
	RedemptionPrice     *big.Int
	PriceTTL            *big.Int
	LastUpdateTimestamp *big.Int
	Price               *big.Int
}

type assetInfo struct {
	Supported bool
	Decimals  uint8
	Scale     *big.Int
	Iou       common.Address
}

func u(x *big.Int) *uint256.Int {
	if x == nil {
		return new(uint256.Int)
	}
	r, _ := uint256.FromBig(x)
	return r
}

// price8To18 normalises an oracle price to 8 decimals as ClearOracle does, then to 1e18.
func price8To18(price *big.Int, oracleDecimals uint8) *uint256.Int {
	r := u(price)
	if oracleDecimals > 8 {
		r.Div(r, uint256.NewInt(1).Exp(uint256.NewInt(10), uint256.NewInt(uint64(oracleDecimals-8))))
	} else if oracleDecimals < 8 {
		r.Mul(r, uint256.NewInt(1).Exp(uint256.NewInt(10), uint256.NewInt(uint64(8-oracleDecimals))))
	}
	return r.Mul(r, uint256.NewInt(1e10))
}

func (t *PoolTracker) GetNewPoolState(ctx context.Context, p entity.Pool, _ pool.GetNewPoolStateParams) (entity.Pool, error) {
	var static StaticExtra
	if p.StaticExtra != "" {
		if err := json.Unmarshal([]byte(p.StaticExtra), &static); err != nil {
			return p, err
		}
	}
	isMeta, n := static.BasePool != "", len(p.Tokens)

	// Stage 1: the oracle (the factory can repoint it) and the immutable scales and IOUs.
	var oracle common.Address
	var nativeScale *big.Int
	var assets = make([]assetInfo, n)
	var nativeIou, baseLpIou common.Address
	req := t.ethrpcClient.NewRequest().SetContext(ctx)
	req.AddCall(&ethrpc.Call{ABI: clearABI, Target: t.config.Factory, Method: "oracle"}, []any{&oracle})
	if len(static.IOUs) != n {
		if isMeta {
			req.AddCall(&ethrpc.Call{ABI: clearABI, Target: p.Address, Method: "nativeScale"}, []any{&nativeScale}).
				AddCall(&ethrpc.Call{ABI: clearABI, Target: p.Address, Method: "baseLpIou"}, []any{&baseLpIou}).
				AddCall(&ethrpc.Call{ABI: clearABI, Target: p.Address, Method: "nativeIou"}, []any{&nativeIou})
		} else {
			for i, tk := range p.Tokens {
				req.AddCall(&ethrpc.Call{ABI: clearABI, Target: p.Address, Method: "assets",
					Params: []any{common.HexToAddress(tk.Address)}}, []any{&assets[i]})
			}
		}
	}
	if _, err := req.Aggregate(); err != nil {
		return p, err
	}
	if len(static.IOUs) != n {
		static.Scales, static.IOUs = make([]*uint256.Int, n), make([]string, n)
		if isMeta {
			static.Scales[0], static.Scales[1] = uint256.NewInt(1), u(nativeScale)
			static.IOUs[0], static.IOUs[1] = hexutil.Encode(baseLpIou[:]), hexutil.Encode(nativeIou[:])
		} else {
			for i, a := range assets {
				if !a.Supported {
					return p, ErrInvalidToken
				}
				static.Scales[i], static.IOUs[i] = u(a.Scale), hexutil.Encode(a.Iou[:])
			}
		}
	}

	// Stage 2: all mutable state in one call, pinned to one block.
	var (
		extra   Extra
		paused  bool
		minBps  *big.Int
		trigger *big.Int
		target  *big.Int
		dev     *big.Int
		supply  *big.Int
		accs    = make([]*big.Int, n)
		ious    = make([]*big.Int, n)
		oracles = make([]oracleConfig, n)
		priced  = func(i int) bool { return !isMeta || i == 1 }
		pAddr   = func(i int) common.Address { return common.HexToAddress(p.Tokens[i].Address) }
		call    = func(target, method string, params ...any) *ethrpc.Call {
			return &ethrpc.Call{ABI: clearABI, Target: target, Method: method, Params: params}
		}
	)
	req = t.ethrpcClient.NewRequest().SetContext(ctx)
	req.AddCall(call(p.Address, "paused"), []any{&paused}).
		AddCall(call(p.Address, "swapSpreadMinBps"), []any{&minBps})
	if isMeta {
		req.AddCall(call(p.Address, "targetBaseLpBps"), []any{&target}).
			AddCall(call(p.Address, "rebalanceDeviationBps"), []any{&dev})
	} else {
		req.AddCall(call(p.Address, "rebalanceTriggerBps"), []any{&trigger}).
			AddCall(call(p.Address, "totalSupply"), []any{&supply})
	}
	for i := range p.Tokens {
		req.AddCall(call(p.Address, "accountedBalance", pAddr(i)), []any{&accs[i]}).
			AddCall(call(static.IOUs[i], "totalSupply"), []any{&ious[i]})
		if priced(i) {
			req.AddCall(call(oracle.Hex(), "oracleConfiguration", pAddr(i)), []any{&oracles[i]})
		}
	}
	resp, err := req.Aggregate()
	if err != nil {
		return p, err
	}

	extra.Paused, extra.SwapSpreadMinBps = paused, minBps.Uint64()
	if isMeta {
		extra.TargetBaseLpBps, extra.DeviationBps = target.Uint64(), dev.Uint64()
	} else {
		extra.TriggerBps, extra.TotalSupply = trigger.Uint64(), u(supply)
	}
	extra.Accounted, extra.IOUSupply = make([]*uint256.Int, n), make([]*uint256.Int, n)
	extra.Price, extra.Redemption = make([]*uint256.Int, n), make([]*uint256.Int, n)
	extra.Expiry = 1<<63 - 1
	p.Reserves = make([]string, n)
	for i := range p.Tokens {
		extra.Accounted[i], extra.IOUSupply[i] = u(accs[i]), u(ious[i])
		p.Reserves[i] = extra.Accounted[i].Dec()
		if !priced(i) {
			continue
		}
		o := oracles[i]
		if !o.Enabled {
			return p, ErrZeroPrice
		}
		extra.Price[i] = price8To18(o.Price, o.OracleDecimals)
		extra.Redemption[i] = price8To18(o.RedemptionPrice, 8)
		extra.Expiry = min(extra.Expiry, int64(o.LastUpdateTimestamp.Uint64()+o.PriceTTL.Uint64()))
	}

	extraBytes, err := json.Marshal(extra)
	if err != nil {
		return p, err
	}
	staticBytes, err := json.Marshal(static)
	if err != nil {
		return p, err
	}
	p.Extra, p.StaticExtra = string(extraBytes), string(staticBytes)
	p.Timestamp = time.Now().Unix()
	if resp.BlockNumber != nil {
		p.BlockNumber = resp.BlockNumber.Uint64()
	}
	return p, nil
}
