package monolith

import (
	"errors"
	"math/big"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	u256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	bignum "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

// nowFn returns the block timestamp estimate; replaced in tests.
var nowFn = defaultNow

func defaultNow() uint64 { return uint64(time.Now().Unix()) }

// PoolSimulator models a Monolith Lender PSM. Tokens: [coin, psmAsset]. Buy: psmAsset -> coin
// (mint); sell: coin -> psmAsset (burn).
type PoolSimulator struct {
	pool.Pool
	Extra
	StaticExtra
}

func NewPoolSimulator(p entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(p.Extra), &extra); err != nil {
		return nil, err
	}
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}
	if extra.FreePsmAssets == nil {
		return nil, ErrInvalidSwapInfo
	}

	return &PoolSimulator{
		Pool: pool.Pool{Info: pool.PoolInfo{
			Address:     p.Address,
			Exchange:    p.Exchange,
			Type:        p.Type,
			Tokens:      lo.Map(p.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address }),
			Reserves:    lo.Map(p.Reserves, func(r string, _ int) *big.Int { return bignum.NewBig(r) }),
			BlockNumber: p.BlockNumber,
		}},
		Extra:       extra,
		StaticExtra: staticExtra,
	}, nil
}

// assetToCoin mirrors the decimals scaling in Lender.getBuyAmountOut.
func (s *PoolSimulator) assetToCoin(res, assets *uint256.Int) (*uint256.Int, error) {
	switch d := uint(s.AssetDecimals); {
	case d > coinDecimals:
		return res.Div(assets, u256.TenPow(d-coinDecimals)), nil
	case d < coinDecimals:
		if _, o := res.MulOverflow(assets, u256.TenPow(coinDecimals-d)); o {
			return nil, ErrOverflow
		}
		return res, nil
	}
	return res.Set(assets), nil
}

// coinToAsset mirrors the decimals scaling in Lender.getSellAmountOut.
func (s *PoolSimulator) coinToAsset(res, coins *uint256.Int) (*uint256.Int, error) {
	switch d := uint(s.AssetDecimals); {
	case d < coinDecimals:
		return res.Div(coins, u256.TenPow(coinDecimals-d)), nil
	case d > coinDecimals:
		if _, o := res.MulOverflow(coins, u256.TenPow(d-coinDecimals)); o {
			return nil, ErrOverflow
		}
		return res, nil
	}
	return res.Set(coins), nil
}

func (s *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	tokenIn, tokenOut := params.TokenAmountIn.Token, params.TokenOut
	idxIn, idxOut := s.GetTokenIndex(tokenIn), s.GetTokenIndex(tokenOut)
	if idxIn < 0 || idxOut < 0 || idxIn == idxOut {
		return nil, ErrInvalidToken
	}
	amountIn, overflow := uint256.FromBig(params.TokenAmountIn.Amount)
	if overflow {
		return nil, ErrOverflow
	}
	if amountIn.IsZero() {
		return nil, ErrZeroAmount
	}

	now := nowFn()
	isBuy := idxIn == 1
	var amountOut, fee, assets, shares, psmAssets uint256.Int
	var psmUsds uint256.Int
	var err error
	var chi uint256.Int
	hasVault := s.Vault != ""
	if hasVault {
		if chi, err = chiAt(s.Chi, s.Ssr, s.Rho, now); err != nil {
			return nil, err
		}
	}

	if isBuy {
		if now >= s.Deadline {
			return nil, ErrDeadlinePassed
		}
		assets.Set(amountIn)
		if hasVault {
			if !s.VaultTotalSupply.Gt(s.VaultMinTotalSupply) {
				return nil, ErrVaultSupplyTooLow
			}
			if s.SUsds != "" {
				if err = s.sparkDeposit(amountIn, &chi, &assets, &shares, &psmUsds); err != nil {
					return nil, err
				}
				psmAssets.Set(amountIn)
			} else if err = s.susdsDeposit(amountIn, &chi, &assets, &shares); err != nil {
				return nil, err
			}
		}
		if _, err = s.assetToCoin(&amountOut, &assets); err != nil {
			return nil, err
		}
		if bps := buyFeeBps(s.DeployTimestamp, s.Deadline, now); bps > 0 {
			if _, o := fee.MulOverflow(&amountOut, uint256.NewInt(bps)); o {
				return nil, ErrOverflow
			}
			fee.Div(&fee, u256.TenPow(4))
			amountOut.Sub(&amountOut, &fee)
		}
	} else {
		if _, err = s.coinToAsset(&assets, amountIn); err != nil {
			return nil, err
		}
		if s.FreePsmAssets.Lt(&assets) {
			return nil, ErrInsufficientLiquidity
		}
		amountOut.Set(&assets)
		if hasVault {
			if s.SUsds != "" {
				if err = s.sparkRedeem(&assets, &chi, &amountOut, &shares, &psmUsds); err != nil {
					return nil, err
				}
				psmAssets.Set(&amountOut)
			} else if err = s.susdsRedeem(&assets, &chi, &amountOut, &shares); err != nil {
				return nil, err
			}
		}
	}
	if amountOut.IsZero() {
		return nil, ErrZeroAmount
	}
	gas := lo.Ternary(isBuy, buyGas, sellGas)
	if s.SUsds != "" {
		gas = lo.Ternary(isBuy, sparkBuyGas, sparkSellGas)
	}

	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: tokenOut, Amount: amountOut.ToBig()},
		Fee:            &pool.TokenAmount{Token: s.Info.Tokens[0], Amount: fee.ToBig()},
		Gas:            gas,
		SwapInfo: &SwapInfo{IsBuy: isBuy, Assets: &assets, Shares: &shares, PsmUsds: &psmUsds,
			PsmAssets: &psmAssets},
	}, nil
}

// CalcAmountIn binary searches CalcAmountOut, which is non-decreasing in amountIn until a liquidity
// limit rejects it. Above the limit, the largest accepted input is returned as a partial fill.
func (s *PoolSimulator) CalcAmountIn(params pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	want := params.TokenAmountOut.Amount
	if want.Sign() <= 0 {
		return nil, ErrZeroAmount
	}
	quote := func(amountIn *uint256.Int) (*pool.CalcAmountOutResult, error) {
		return s.CalcAmountOut(pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: params.TokenIn, Amount: amountIn.ToBig()},
			TokenOut:      params.TokenAmountOut.Token,
		})
	}
	// Invariant: lo falls short of want, hi reaches it or is rejected.
	var lo, hi, mid uint256.Int
	for hi.SetOne(); hi.BitLen() < 256; hi.Lsh(&hi, 1) {
		if res, err := quote(&hi); (err != nil && !errors.Is(err, ErrZeroAmount)) ||
			(err == nil && res.TokenAmountOut.Amount.Cmp(want) >= 0) {
			break
		}
		lo.Set(&hi)
	}
	for mid.Sub(&hi, &lo).GtUint64(1) {
		mid.Add(&lo, mid.Rsh(&mid, 1))
		if res, err := quote(&mid); errors.Is(err, ErrZeroAmount) ||
			(err == nil && res.TokenAmountOut.Amount.Cmp(want) < 0) {
			lo.Set(&mid)
		} else {
			hi.Set(&mid)
		}
		mid.Sub(&hi, &lo)
	}

	amountIn, remaining := &hi, new(big.Int)
	res, err := quote(amountIn)
	if err != nil {
		if lo.IsZero() {
			return nil, err
		}
		amountIn = &lo
		if res, err = quote(amountIn); err != nil {
			return nil, err
		}
		remaining.Sub(want, res.TokenAmountOut.Amount)
	}

	return &pool.CalcAmountInResult{
		TokenAmountIn:           &pool.TokenAmount{Token: params.TokenIn, Amount: amountIn.ToBig()},
		RemainingTokenAmountOut: &pool.TokenAmount{Token: params.TokenAmountOut.Token, Amount: remaining},
		Fee:                     res.Fee,
		Gas:                     res.Gas,
		SwapInfo:                res.SwapInfo,
	}, nil
}

// susdsDeposit mirrors Lender.buy with an sUSDS PSM vault: shares = assets * RAY / chi, then
// the redeemable assets are shares * chi / RAY (sUSDS.previewRedeem).
func (s *PoolSimulator) susdsDeposit(in, chi, redeemable, shares *uint256.Int) error {
	if _, o := shares.MulOverflow(in, ray); o {
		return ErrOverflow
	}
	shares.Div(shares, chi)
	if shares.IsZero() {
		return ErrZeroAmount
	}
	if _, o := redeemable.MulOverflow(shares, chi); o {
		return ErrOverflow
	}
	redeemable.Div(redeemable, ray)
	return nil
}

// susdsRedeem mirrors Lender.sell with an sUSDS PSM vault: convertToShares rounds down and
// redeem pays shares * chi / RAY.
func (s *PoolSimulator) susdsRedeem(assets, chi, out, shares *uint256.Int) error {
	if _, o := shares.MulOverflow(assets, ray); o {
		return ErrOverflow
	}
	shares.Div(shares, chi)
	if shares.Gt(s.LenderShares) {
		return ErrInsufficientLiquidity
	}
	if _, o := out.MulOverflow(shares, chi); o {
		return ErrOverflow
	}
	out.Div(out, ray)
	return nil
}

// sparkDeposit mirrors Lender.buy with a Spark UsdcVault: the vault sells USDC into the Lite PSM
// for USDS (minus tin), deposits it into sUSDS, and the Lender values the shares with
// UsdcVault.previewRedeem (falls back to convertToAssets when tout is halted).
func (s *PoolSimulator) sparkDeposit(in, chi, redeemable, shares, usds *uint256.Int) error {
	if !s.Tin.Lt(wad) {
		return ErrPsmHalted
	}
	var fee uint256.Int
	if _, o := usds.MulOverflow(in, u256.TenPow(12)); o {
		return ErrOverflow
	}
	if _, o := fee.MulOverflow(usds, s.Tin); o {
		return ErrOverflow
	}
	usds.Sub(usds, fee.Div(&fee, wad))
	if usds.Gt(s.PsmDai) {
		return ErrInsufficientLiquidity
	}
	if err := s.susdsDeposit(usds, chi, redeemable, shares); err != nil {
		return err
	}
	// redeemable now holds USDS; convert it to USDC.
	return s.usdsToGem(redeemable)
}

// sparkRedeem mirrors Lender.sell with a Spark UsdcVault: shares come from
// sUSDS.convertToShares(assets * 1e12), redeem pays the sUSDS value converted to USDC at tout.
func (s *PoolSimulator) sparkRedeem(assets, chi, out, shares, usds *uint256.Int) error {
	if s.Tout.Eq(u256.UMax) {
		return ErrPsmHalted
	}
	var assets18 uint256.Int
	assets18.Mul(assets, u256.TenPow(12)) // assets <= freePsmAssets, far below 2^256 / 1e12
	if err := s.susdsRedeem(&assets18, chi, usds, shares); err != nil {
		return err
	}
	out.Set(usds)
	if err := s.usdsToGem(out); err != nil {
		return err
	}
	if out.Gt(s.PsmPocket) {
		return ErrInsufficientLiquidity
	}
	// Lite PSM buyGem pulls assets * 1e12 plus the tout fee in USDS.
	usds.Mul(out, u256.TenPow(12))
	var fee uint256.Int
	fee.Mul(usds, s.Tout)
	usds.Add(usds, fee.Div(&fee, wad))
	return nil
}

// usdsToGem mirrors UsdcVault._psmUsdsInToGemOut: floor(usds * 1e6 / (WAD + tout)); a halted
// tout (max) only reaches here through the Lender's convertToAssets fallback: usds / 1e12.
func (s *PoolSimulator) usdsToGem(v *uint256.Int) error {
	if s.Tout.Eq(u256.UMax) {
		v.Div(v, u256.TenPow(12))
		return nil
	}
	var den uint256.Int
	den.Add(wad, s.Tout)
	if _, o := v.MulOverflow(v, u256.TenPow(6)); o {
		return ErrOverflow
	}
	v.Div(v, &den)
	return nil
}

func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	info, ok := params.SwapInfo.(*SwapInfo)
	if !ok {
		return
	}
	free := new(uint256.Int)
	if info.IsBuy {
		free.Add(s.FreePsmAssets, info.Assets)
	} else {
		free.Sub(s.FreePsmAssets, info.Assets)
	}
	s.FreePsmAssets = free
	if s.Vault != "" {
		supply, shares := new(uint256.Int), new(uint256.Int)
		if info.IsBuy {
			supply.Add(s.VaultTotalSupply, info.Shares)
			shares.Add(s.LenderShares, info.Shares)
		} else {
			supply.Sub(s.VaultTotalSupply, info.Shares)
			shares.Sub(s.LenderShares, info.Shares)
		}
		s.VaultTotalSupply, s.LenderShares = supply, shares
	}
	if s.SUsds != "" {
		dai, pocket := new(uint256.Int), new(uint256.Int)
		if info.IsBuy {
			dai.Sub(s.PsmDai, info.PsmUsds)
			pocket.Add(s.PsmPocket, info.PsmAssets)
		} else {
			dai.Add(s.PsmDai, info.PsmUsds)
			pocket.Sub(s.PsmPocket, info.PsmAssets)
		}
		s.PsmDai, s.PsmPocket = dai, pocket
	}
}

// CloneState is shallow: UpdateBalance replaces the uint256 pointers instead of mutating them.
func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *s
	return &cloned
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return Meta{BlockNumber: s.Info.BlockNumber}
}
