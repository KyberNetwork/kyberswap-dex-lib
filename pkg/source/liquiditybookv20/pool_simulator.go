package liquiditybookv20

import (
	"math/big"
	"slices"
	"sort"
	"strings"

	"github.com/KyberNetwork/logger"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

type PoolSimulator struct {
	pool.Pool

	blockTimestamp uint64
	feeParams      feeParameters
	activeBinID    uint32
	bins           []Bin

	// swapInLimits is swapInLimit per direction (index 1 when swapping X for Y): getSwapOut fails a larger amount at
	// once. NewPoolSimulator sets it and quotes only read it. nil (after UpdateBalance or msgpack decoding) is unused.
	swapInLimits [2]*big.Int `msgpack:"-"`
}

var _ = pool.RegisterFactory0(DexTypeLiquidityBookV20, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var (
		tokens   = make([]string, 2)
		reserves = make([]*big.Int, 2)

		extra Extra
	)

	if len(entityPool.Reserves) == 2 && len(entityPool.Tokens) == 2 {
		tokens[0] = entityPool.Tokens[0].Address
		reserves[0] = bignumber.NewBig10(entityPool.Reserves[0])

		tokens[1] = entityPool.Tokens[1].Address
		reserves[1] = bignumber.NewBig10(entityPool.Reserves[1])
	}

	err := json.Unmarshal([]byte(entityPool.Extra), &extra)
	if err != nil {
		return nil, err
	}

	info := pool.PoolInfo{
		Address:     strings.ToLower(entityPool.Address),
		SwapFee:     nil,
		Exchange:    entityPool.Exchange,
		Type:        entityPool.Type,
		Tokens:      tokens,
		Reserves:    reserves,
		BlockNumber: entityPool.BlockNumber,
	}

	p := &PoolSimulator{
		Info:           info,
		blockTimestamp: extra.RpcBlockTimestamp,
		feeParams:      extra.FeeParameters,
		activeBinID:    extra.ActiveBinID,
		bins:           extra.Bins,
	}
	p.swapInLimits = [2]*big.Int{p.swapInLimit(false), p.swapInLimit(true)}
	return p, nil
}

// swapInLimit is what a swap takes in when it crosses every bin: a larger amount crosses them all the same way and
// then fails with ErrNotFoundBinID. It is nil if the swap fails on the way.
func (p *PoolSimulator) swapInLimit(swapForY bool) *big.Int {
	active, err := p.findBinArrIndex(p.activeBinID)
	if err != nil {
		return nil
	}
	step := 1
	if swapForY {
		step = -1
	}

	fp := p.feeParams
	fp.updateVariableFeeParameters(p.blockTimestamp, p.activeBinID)
	limit, unbounded := new(big.Int), new(big.Int).Lsh(bignumber.One, 512)
	for i := int(active); i >= 0 && i < len(p.bins); i += step {
		bin := &p.bins[i]
		if bin.isEmptyForSwap(!swapForY) {
			continue
		}
		amountIn, _, fee, _, err := bin.getAmounts(&fp, bin.ID, swapForY, unbounded)
		if err != nil {
			return nil
		}
		limit.Add(limit, amountIn).Add(limit, fee)
	}
	return limit
}

func (p *PoolSimulator) CalcAmountOut(param pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	return p.calcAmountOut(param, p.getSwapOut)
}

// calcAmountOut is CalcAmountOut with the swap made by getSwapOut.
func (p *PoolSimulator) calcAmountOut(param pool.CalcAmountOutParams,
	getSwapOut func(amountIn *big.Int, swapForY bool) (*getSwapOutResult, error)) (*pool.CalcAmountOutResult, error) {
	tokenAmountIn := param.TokenAmountIn
	tokenOut := param.TokenOut
	err := p.validateTokens([]string{tokenAmountIn.Token, tokenOut})
	if err != nil {
		return nil, err
	}
	amountIn := tokenAmountIn.Amount
	swapForY := tokenAmountIn.Token == p.Info.Tokens[0]

	swapOutResult, err := getSwapOut(amountIn, swapForY)
	if err != nil {
		return nil, err
	}

	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{
			Token:  tokenOut,
			Amount: swapOutResult.AmountOut,
		},
		Fee: &pool.TokenAmount{
			Token:  tokenAmountIn.Token,
			Amount: swapOutResult.Fee,
		},
		Gas: baseGas + perBinGas*int64(len(swapOutResult.BinsReserveChanges)),
		SwapInfo: SwapInfo{
			BinsReserveChanges: swapOutResult.BinsReserveChanges,
			NewFeeParameters:   swapOutResult.FeeParameters,
			NewActiveID:        swapOutResult.NewActiveID,
		},
	}, nil
}

func (p *PoolSimulator) getSwapOut(amountIn *big.Int, swapForY bool) (*getSwapOutResult, error) {
	if err := p.checkSwapInLimit(amountIn, swapForY); err != nil {
		return nil, err
	}
	st := p.swapOutStart()
	return p.swapOutFrom(&st, new(big.Int).Set(amountIn), swapForY, nil)
}

// checkSwapInLimit fails an amount above the direction's swap-in limit, as getSwapOut does at once.
func (p *PoolSimulator) checkSwapInLimit(amountIn *big.Int, swapForY bool) error {
	limit := p.swapInLimits[0]
	if swapForY {
		limit = p.swapInLimits[1]
	}
	if limit != nil && amountIn.Cmp(limit) > 0 {
		return ErrNotFoundBinID
	}
	return nil
}

// swapOutState is where a swap of an amount in stands at the top of its loop over bins: the bin it
// is at, the fee parameters, and what it has taken out, paid and put into the bins before it.
type swapOutState struct {
	id                 uint32
	fp                 feeParameters
	amountOut, swapFee *big.Int
	binsReserveChanges []binReserveChanges
}

// swapOutStart is the state a swap starts at.
func (p *PoolSimulator) swapOutStart() swapOutState {
	// All fields are value type, so we can copy directly.
	fp := p.feeParams
	fp.updateVariableFeeParameters(p.blockTimestamp, p.activeBinID)
	return swapOutState{id: p.activeBinID, fp: fp, amountOut: new(big.Int), swapFee: new(big.Int)}
}

// swapOutFrom goes on with the swap at st with amountInLeft still to swap. When atTop is set, it is
// called at the top of each loop after the first with the state and what is left, and stops the
// swap, with no result, when it answers false.
func (p *PoolSimulator) swapOutFrom(st *swapOutState, amountInLeft *big.Int, swapForY bool,
	atTop func(*swapOutState, *big.Int) bool) (*getSwapOutResult, error) {
	var (
		amountOut = st.amountOut
		swapFee   = st.swapFee
	)
	fp := &st.fp

	for {
		id := st.id
		binArrIdx, err := p.findBinArrIndex(id)
		if err != nil {
			return nil, err
		}
		bin := p.bins[binArrIdx]
		if !bin.isEmptyForSwap(!swapForY) {
			amountInToBin, amountOutOfBin, totalFee, _, err := bin.getAmounts(fp, id, swapForY, amountInLeft)
			if err != nil {
				return nil, err
			}

			swapFee.Add(swapFee, totalFee)

			amountInLeft.Sub(amountInLeft, new(big.Int).Add(amountInToBin, totalFee))
			amountOut.Add(amountOut, amountOutOfBin)

			newBinReserveChanges := newBinReserveChanges(
				id, !swapForY, amountInToBin, amountOutOfBin,
			)
			st.binsReserveChanges = append(st.binsReserveChanges, newBinReserveChanges)
		}

		if amountInLeft.Sign() == 0 {
			break
		}

		nextID, err := p.getNextNonEmptyBin(swapForY, id)
		if err != nil {
			return nil, err
		}

		st.id = nextID
		if atTop != nil && !atTop(st, amountInLeft) {
			return nil, nil
		}
	}

	ret := getSwapOutResult{
		AmountOut:          amountOut,
		Fee:                swapFee,
		BinsReserveChanges: st.binsReserveChanges,
		FeeParameters:      *fp,
		NewActiveID:        st.id,
	}

	return &ret, nil
}

func (p *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	p.swapInLimits = [2]*big.Int{}

	swapInfo, ok := params.SwapInfo.(SwapInfo)
	if !ok {
		logger.WithFields(logger.Fields{
			"address": p.Info.Address,
		}).Warn("invalid swap info")
	}

	// update total reserves
	for idx, reserve := range p.Info.Reserves {
		if strings.EqualFold(p.Info.Tokens[idx], params.TokenAmountIn.Token) {
			p.Info.Reserves[idx] = new(big.Int).Add(reserve, params.TokenAmountIn.Amount)
		}
		if strings.EqualFold(p.Info.Tokens[idx], params.TokenAmountOut.Token) {
			p.Info.Reserves[idx] = new(big.Int).Sub(reserve, params.TokenAmountOut.Amount)
		}
	}

	// active bin ID
	p.activeBinID = swapInfo.NewActiveID

	// fee
	p.feeParams = swapInfo.NewFeeParameters

	// update reserves of bins
	totalBinReserveChanges := make(map[uint32]binReserveChanges)
	for _, b := range swapInfo.BinsReserveChanges {
		changes, ok := totalBinReserveChanges[b.BinID]
		if !ok {
			changes = binReserveChanges{
				BinID:      b.BinID,
				AmountXIn:  new(big.Int),
				AmountXOut: new(big.Int),
				AmountYIn:  new(big.Int),
				AmountYOut: new(big.Int),
			}
		}
		changes.AmountXIn.Add(changes.AmountXIn, b.AmountXIn)
		changes.AmountXOut.Add(changes.AmountXOut, b.AmountXOut)
		changes.AmountYIn.Add(changes.AmountYIn, b.AmountYIn)
		changes.AmountYOut.Add(changes.AmountYOut, b.AmountYOut)

		totalBinReserveChanges[b.BinID] = changes
	}
	newBins := []Bin{}
	for _, b := range p.bins {
		newBin := Bin{
			ID:       b.ID,
			ReserveX: new(big.Int).Set(b.ReserveX),
			ReserveY: new(big.Int).Set(b.ReserveY),
		}

		changes, ok := totalBinReserveChanges[newBin.ID]
		if ok {
			newBin.ReserveX.Add(new(big.Int).Sub(newBin.ReserveX, changes.AmountXOut), changes.AmountXIn)
			newBin.ReserveY.Add(new(big.Int).Sub(newBin.ReserveY, changes.AmountYOut), changes.AmountYIn)
		}

		// The active bin stays, empty or not: a swap starts there and finds the next bin by its place.
		if !newBin.isEmpty() || newBin.ID == p.activeBinID {
			newBins = append(newBins, newBin)
		}
	}
	sort.Slice(newBins, func(i, j int) bool {
		return newBins[i].ID < newBins[j].ID
	})
	p.bins = newBins
}

// CloneState is a typed copy. UpdateBalance never writes a big.Int in place: it assigns new reserves and a new
// slice of bins of new big.Ints, so the clone shares them safely and only needs its own Reserves slice.
// feeParams and activeBinID are values, and so is swapInLimits, whose big.Ints are only read. Without CloneState,
// the generic clone fallback cloned this simulator with go-clone's Slowly, which stores pointers without GC write
// barriers.
func (p *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *p
	cloned.Info.Reserves = slices.Clone(p.Info.Reserves)
	return &cloned
}

func (t *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return pool.MetaInfo{BlockNumber: t.Info.BlockNumber}
}

func (p *PoolSimulator) validateTokens(tokens []string) error {
	for _, t := range tokens {
		if p.GetTokenIndex(t) < 0 {
			return ErrInvalidToken
		}
	}
	return nil
}

func (p *PoolSimulator) findBinArrIndex(binID uint32) (uint32, error) {
	if len(p.bins) == 0 {
		return 0, ErrNotFoundBinID
	}

	var (
		l = 0
		r = len(p.bins)
	)

	for r-l > 1 {
		m := (r + l) >> 1
		if p.bins[m].ID <= binID {
			l = m
		} else {
			r = m
		}
	}

	if p.bins[l].ID != binID {
		return 0, ErrNotFoundBinID
	}

	return uint32(l), nil
}

func (p *PoolSimulator) getNextNonEmptyBin(swapForY bool, id uint32) (uint32, error) {
	if swapForY {
		return p.findFirstRight(id)
	}

	return p.findFirstLeft(id)
}

func (p *PoolSimulator) findFirstRight(id uint32) (uint32, error) {
	idx, err := p.findBinArrIndex(id)
	if err != nil {
		return 0, err
	}
	if idx == 0 {
		return 0, ErrNotFoundBinID
	}
	return p.bins[idx-1].ID, nil
}

func (p *PoolSimulator) findFirstLeft(id uint32) (uint32, error) {
	idx, err := p.findBinArrIndex(id)
	if err != nil {
		return 0, err
	}
	if idx == uint32(len(p.bins)-1) {
		return 0, ErrNotFoundBinID
	}
	return p.bins[idx+1].ID, nil
}
