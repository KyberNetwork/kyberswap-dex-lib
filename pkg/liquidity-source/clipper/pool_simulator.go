package clipper

import (
	"math"
	"strings"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	pool.Sim
	extra Extra

	addressToToken map[string]PoolAsset
	symbolToToken  map[string]PoolAsset
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	reserves := make([]uint256.Int, len(entityPool.Reserves))
	for i, reserve := range entityPool.Reserves {
		if err := reserves[i].SetFromDecimal(reserve); err != nil {
			return nil, err
		}
	}

	return &PoolSimulator{
		Sim: pool.Sim{Info: pool.SimInfo{
			Address:  strings.ToLower(entityPool.Address),
			Exchange: entityPool.Exchange,
			Type:     entityPool.Type,
			Tokens: lo.Map(entityPool.Tokens,
				func(item *entity.PoolToken, index int) string { return item.Address }),
			Reserves:    reserves,
			BlockNumber: entityPool.BlockNumber,
		}},
		extra: extra,
		addressToToken: lo.SliceToMap(extra.Assets,
			func(item PoolAsset) (string, PoolAsset) { return item.Address, item }),
		symbolToToken: lo.SliceToMap(extra.Assets,
			func(item PoolAsset) (string, PoolAsset) { return item.Symbol, item }),
	}, nil
}

func (p *PoolSimulator) CanSwapTo(address string) []string {
	tokenIndex := p.GetTokenIndex(address)
	if tokenIndex == -1 {
		return nil
	}

	token, ok := p.addressToToken[address]
	if !ok {
		return nil
	}

	swapToTokens := make([]string, 0, len(p.Info.Tokens)-1)

	for _, pairs := range p.extra.Pairs {
		var swapToSymbol string

		if pairs.Assets[0] == token.Symbol {
			swapToSymbol = pairs.Assets[1]
		}
		if pairs.Assets[1] == token.Symbol {
			swapToSymbol = pairs.Assets[0]
		}

		if swapToSymbol == "" {
			continue
		}

		swapToToken, ok := p.symbolToToken[swapToSymbol]
		if !ok {
			continue
		}

		swapToTokens = append(swapToTokens, swapToToken.Address)
	}

	return swapToTokens
}

func (p *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	// Find the pair that has the same token as the input & output token
	assetIn, ok := p.addressToToken[params.TokenAmountIn.Token]
	if !ok {
		return nil, ErrInvalidTokenIn
	}

	assetOut, ok := p.addressToToken[params.TokenOut]
	if !ok {
		return nil, ErrInvalidTokenOut
	}

	var pairInfo PoolPair
	for _, pair := range p.extra.Pairs {
		if (pair.Assets[0] == assetIn.Symbol && pair.Assets[1] == assetOut.Symbol) ||
			(pair.Assets[0] == assetOut.Symbol && pair.Assets[1] == assetIn.Symbol) {
			pairInfo = pair
			break
		}
	}

	if pairInfo == (PoolPair{}) {
		return nil, ErrInvalidPair
	}

	// We used to use Closed Formed Solution, suggested by Clipper.
	// However, it's not accurate, leading Build route often fails.
	// So we switch to the Accurate Calculation.

	inX := u256ToFloat(&params.TokenAmountIn.Amount)
	inX /= math.Pow10(int(assetIn.Decimals))

	pX := assetIn.PriceInUSD

	if inX*pX < 0.1 {
		return nil, ErrMinAmountInNotEnough
	}

	qX := u256ToFloat(assetIn.Quantity)
	qX /= math.Pow10(int(assetIn.Decimals))
	wX := float64(assetIn.ListingWeight)

	pY := assetOut.PriceInUSD
	qY := u256ToFloat(assetOut.Quantity)
	qY /= math.Pow10(int(assetOut.Decimals))
	wY := float64(assetOut.ListingWeight)

	M := (basisPoint - pairInfo.FeeInBasisPoints) / basisPoint

	k := p.extra.K

	first := math.Pow(pX*qX, 1-k) / math.Pow(wX, k)
	second := math.Pow(pY*qY, 1-k) / math.Pow(wY, k)
	third := math.Pow(pX*(qX+M*inX), 1-k) / math.Pow(wX, k)

	numerator := (first + second - third) * math.Pow(wY, k)
	numerator = math.Pow(numerator, 1/(1-k))

	outY := qY - numerator/pY
	outY *= math.Pow10(int(assetOut.Decimals))
	if math.IsNaN(outY) {
		return nil, ErrAmountOutNaN
	}

	res := &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: assetOut.Address},

		Gas: defaultGas,

		SwapInfo: SwapInfo{
			ChainID:           p.extra.ChainID,
			TimeInSeconds:     p.extra.TimeInSeconds,
			InputAmount:       params.TokenAmountIn.Amount.Dec(),
			InputAssetSymbol:  assetIn.Symbol,
			OutputAssetSymbol: assetOut.Symbol,
		},
	}
	if !setFromFloat(&res.TokenAmountOut.Amount, outY) {
		return nil, ErrInvalidAmountOut
	}
	return res, nil
}

// u256ToFloat rounds to the nearest float64; uint256.Float64 truncates above 2^64.
func u256ToFloat(x *uint256.Int) float64 {
	bitLen := x.BitLen()
	if bitLen <= 64 {
		return float64(x.Uint64())
	}
	shift := uint(bitLen - 64)
	var top, back uint256.Int
	top.Rsh(x, shift)
	hi := top.Uint64()
	// A set sticky bit keeps the dropped low bits from turning a non-tie into a tie.
	if back.Lsh(&top, shift); !back.Eq(x) {
		hi |= 1
	}
	return math.Ldexp(float64(hi), int(shift))
}

// setFromFloat sets z to f truncated toward zero; it reports false if that is negative or above 256 bits.
func setFromFloat(z *uint256.Int, f float64) bool {
	f = math.Trunc(f)
	if f < 0 || math.IsInf(f, 0) {
		return false
	}
	if f < 1<<64 {
		z.SetUint64(uint64(f))
		return true
	}
	// f = frac * 2^exp with a 53-bit mantissa, so the shift is exact.
	frac, exp := math.Frexp(f)
	if exp > 256 {
		return false
	}
	z.Lsh(z.SetUint64(uint64(math.Ldexp(frac, 53))), uint(exp-53))
	return true
}

func (p *PoolSimulator) UpdateState(_ pool.UpdateStateParams) {}

func (p *PoolSimulator) CloneState() pool.IPoolSim { return nil }

func (p *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return pool.MetaInfo{BlockNumber: p.Info.BlockNumber}
}
