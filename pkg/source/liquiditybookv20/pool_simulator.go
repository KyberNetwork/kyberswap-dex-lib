package liquiditybookv20

import (
	"slices"
	"sort"
	"strings"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/logger"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	big256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolSimulator struct {
	pool.Sim

	blockTimestamp uint64
	feeParams      feeParameters
	activeBinID    uint32
	bins           []Bin

	// swapInLimits is swapInLimit per direction (index 1 when swapping X for Y): getSwapOut fails a larger amount at
	// once. NewPoolSimulator sets it and quotes only read it. nil (after UpdateBalance or msgpack decoding) is unused.
	swapInLimits [2]*uint256.Int `msgpack:"-"`
}

var _ = pool.RegisterFactory0(DexTypeLiquidityBookV20, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	p := &PoolSimulator{
		Sim:            sim,
		blockTimestamp: extra.RpcBlockTimestamp,
		feeParams:      extra.FeeParameters,
		activeBinID:    extra.ActiveBinID,
		bins:           extra.Bins,
	}
	p.swapInLimits = [2]*uint256.Int{p.swapInLimit(false), p.swapInLimit(true)}
	return p, nil
}

// swapInLimit is what a swap takes in when it crosses every bin: a larger amount crosses them all the same way and
// then fails with ErrNotFoundBinID. It is nil if the swap fails on the way.
func (p *PoolSimulator) swapInLimit(swapForY bool) *uint256.Int {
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
	limit := new(uint256.Int)
	for i := int(active); i >= 0 && i < len(p.bins); i += step {
		bin := &p.bins[i]
		if bin.isEmptyForSwap(!swapForY) {
			continue
		}
		amountIn, _, fee, _, err := bin.getAmounts(&fp, bin.ID, swapForY, big256.UMax)
		if err != nil {
			return nil
		}
		if _, overflow := limit.AddOverflow(limit, amountIn); overflow {
			return nil
		}
		if _, overflow := limit.AddOverflow(limit, fee); overflow {
			return nil
		}
	}
	return limit
}

func (p *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn := param.TokenAmountIn
	tokenOut := param.TokenOut
	err := p.validateTokens([]string{tokenAmountIn.Token, tokenOut})
	if err != nil {
		return nil, err
	}
	amountIn := tokenAmountIn.Amount
	swapForY := tokenAmountIn.Token == p.Info.Tokens[0]

	swapOutResult, err := p.getSwapOut(&amountIn, swapForY)
	if err != nil {
		return nil, err
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{
			Token:  tokenOut,
			Amount: *swapOutResult.AmountOut,
		},
		Gas: baseGas + perBinGas*int64(len(swapOutResult.BinsReserveChanges)),
		SwapInfo: SwapInfo{
			BinsReserveChanges: swapOutResult.BinsReserveChanges,
			NewFeeParameters:   swapOutResult.FeeParameters,
			NewActiveID:        swapOutResult.NewActiveID,
		},
	}, nil
}

func (p *PoolSimulator) getSwapOut(amountIn *uint256.Int, swapForY bool) (*getSwapOutResult, error) {
	limit := p.swapInLimits[0]
	if swapForY {
		limit = p.swapInLimits[1]
	}
	if limit != nil && amountIn.Cmp(limit) > 0 {
		return nil, ErrNotFoundBinID
	}

	var (
		id                 = p.activeBinID
		amountInLeft       = new(uint256.Int).Set(amountIn)
		amountOut          = new(uint256.Int)
		swapFee            = new(uint256.Int)
		taken              uint256.Int
		binsReserveChanges []binReserveChanges
	)

	// All fields are value type, so we can copy directly.
	fp := p.feeParams
	fp.updateVariableFeeParameters(p.blockTimestamp, id)

	for {
		binArrIdx, err := p.findBinArrIndex(id)
		if err != nil {
			return nil, err
		}
		bin := p.bins[binArrIdx]
		if !bin.isEmptyForSwap(!swapForY) {
			amountInToBin, amountOutOfBin, totalFee, _, err := bin.getAmounts(&fp, id, swapForY, amountInLeft)
			if err != nil {
				return nil, err
			}

			swapFee.Add(swapFee, totalFee)

			amountInLeft.Sub(amountInLeft, taken.Add(amountInToBin, totalFee))
			amountOut.Add(amountOut, amountOutOfBin)

			newBinReserveChanges := newBinReserveChanges(
				id, !swapForY, amountInToBin, amountOutOfBin,
			)
			binsReserveChanges = append(binsReserveChanges, newBinReserveChanges)
		}

		if amountInLeft.IsZero() {
			break
		}

		nextID, err := p.getNextNonEmptyBin(swapForY, id)
		if err != nil {
			return nil, err
		}

		id = nextID
	}

	ret := getSwapOutResult{
		AmountOut:          amountOut,
		Fee:                swapFee,
		BinsReserveChanges: binsReserveChanges,
		FeeParameters:      fp,
		NewActiveID:        id,
	}

	return &ret, nil
}

func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	p.swapInLimits = [2]*uint256.Int{}

	swapInfo, ok := params.SwapInfo.(SwapInfo)
	if !ok {
		logger.WithFields(logger.Fields{
			"address": p.Info.Address,
		}).Warn("invalid swap info")
	}

	// update total reserves
	for idx := range p.Info.Reserves {
		reserve := &p.Info.Reserves[idx]
		if strings.EqualFold(p.Info.Tokens[idx], params.TokenAmountIn.Token) {
			reserve.Add(reserve, &params.TokenAmountIn.Amount)
		}
		if strings.EqualFold(p.Info.Tokens[idx], params.TokenAmountOut.Token) {
			subFloor(reserve, reserve, &params.TokenAmountOut.Amount)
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
			changes.BinID = b.BinID
		}

		changes.AmountXIn.Add(&changes.AmountXIn, &b.AmountXIn)
		changes.AmountXOut.Add(&changes.AmountXOut, &b.AmountXOut)
		changes.AmountYIn.Add(&changes.AmountYIn, &b.AmountYIn)
		changes.AmountYOut.Add(&changes.AmountYOut, &b.AmountYOut)

		totalBinReserveChanges[b.BinID] = changes
	}
	newBins := []Bin{}
	for _, b := range p.bins {
		newBin := Bin{
			ID:       b.ID,
			ReserveX: new(uint256.Int).Set(b.ReserveX),
			ReserveY: new(uint256.Int).Set(b.ReserveY),
		}

		changes, ok := totalBinReserveChanges[newBin.ID]
		if ok {
			subFloor(newBin.ReserveX, newBin.ReserveX.Add(newBin.ReserveX, &changes.AmountXIn), &changes.AmountXOut)
			subFloor(newBin.ReserveY, newBin.ReserveY.Add(newBin.ReserveY, &changes.AmountYIn), &changes.AmountYOut)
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

// subFloor sets z to x - y, or 0 when y is larger: a swap applied to a state it was not quoted on.
func subFloor(z, x, y *uint256.Int) {
	if _, underflow := z.SubOverflow(x, y); underflow {
		z.Clear()
	}
}

// CloneState is a typed copy. UpdateState never writes a bin in place: it assigns a new slice of new bins, so the
// clone shares them safely and only needs its own Reserves slice. feeParams and activeBinID are values, and so is
// swapInLimits, whose ints are only read. Without CloneState, the generic clone fallback cloned this simulator with
// go-clone's Slowly, which stores pointers without GC write barriers.
func (p *PoolSimulator) CloneState() pool.IPoolSim {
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
