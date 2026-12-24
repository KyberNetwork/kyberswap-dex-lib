package gmxglp

import (
	"fmt"
	"maps"
	"strings"

	"github.com/KyberNetwork/logger"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type Gas struct {
	Swap int64
}

type PoolSimulator struct {
	pool.Sim
	vault           *Vault
	vaultUtils      *VaultUtils
	glpManager      *GlpManager
	yearnTokenVault *YearnTokenVault
	gas             Gas
}

var _ = pool.RegisterFactory0(DexTypeGmxGlp, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:             sim,
		vault:           extra.Vault,
		vaultUtils:      NewVaultUtils(extra.Vault),
		glpManager:      extra.GlpManager,
		yearnTokenVault: extra.YearnTokenVault,
		gas:             DefaultGas,
	}, nil
}

func (p *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn := param.TokenAmountIn
	tokenOut := param.TokenOut
	var amountOut *uint256.Int
	var err error
	swapInfo := &gmxGlpSwapInfo{yearnTokenVaultModified: &YearnTokenVault{}}

	if strings.EqualFold(tokenOut, p.yearnTokenVault.Address) {
		amountOut, err = p.MintAndStakeGlp(swapInfo, tokenAmountIn.Token, &tokenAmountIn.Amount)
		if err != nil {
			return nil, err
		}
		amountOut, err = p.yearnTokenVault.Deposit(amountOut)
		if err != nil {
			return nil, err
		}
		swapInfo.calcAmountOutType = calcAmountOutTypeStake
	} else if strings.EqualFold(tokenAmountIn.Token, p.yearnTokenVault.Address) {
		amountOut, err = p.yearnTokenVault.Withdraw(&tokenAmountIn.Amount, swapInfo.yearnTokenVaultModified)
		if err != nil {
			return nil, err
		}
		amountOut, err = p.UnstakeAndRedeemGlp(swapInfo, tokenOut, amountOut)
		if err != nil {
			return nil, err
		}
		swapInfo.calcAmountOutType = calcAmountOutTypeUnStake
	} else {
		return nil, fmt.Errorf("pool gmx-glp %v only allows from/to wBLT token %v",
			p.Info.Address, p.yearnTokenVault.Address)
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *amountOut},
		Gas:            p.gas.Swap,
		SwapInfo:       *swapInfo,
	}, nil
}

func (p *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *p
	vault := *p.vault
	vault.USDGAmounts = maps.Clone(p.vault.USDGAmounts)
	vault.PoolAmounts = maps.Clone(p.vault.PoolAmounts)
	cloned.vault = &vault
	cloned.vaultUtils = NewVaultUtils(&vault)
	yearnTokenVault := *p.yearnTokenVault
	yearnTokenVault.TotalIdle = new(uint256.Int).Set(p.yearnTokenVault.TotalIdle)
	yearnTokenVault.YearnStrategyMap = maps.Clone(p.yearnTokenVault.YearnStrategyMap)
	cloned.yearnTokenVault = &yearnTokenVault
	return &cloned
}

// UpdateState update UsdgAmount only
// https://github.com/gmx-io/gmx-contracts/blob/787d767e033c411f6d083f2725fb54b7fa956f7e/contracts/core/Vault.sol#L547-L548
func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	swapInfo, ok := params.SwapInfo.(gmxGlpSwapInfo)
	if !ok {
		logger.Error("failed to UpdateBalancer for GmpGlp pool, wrong swapInfo type")
		return
	}

	switch swapInfo.calcAmountOutType {
	case calcAmountOutTypeStake:
		p.vault.IncreaseUSDGAmount(params.TokenAmountIn.Token, swapInfo.mintAmount)
		p.vault.IncreasePoolAmount(params.TokenAmountIn.Token, swapInfo.amountAfterFees)
	case calcAmountOutTypeUnStake:
		p.vault.DecreaseUSDGAmount(params.TokenAmountOut.Token, swapInfo.usdgAmount)
		p.vault.DecreasePoolAmount(params.TokenAmountOut.Token, swapInfo.redemptionAmount)
	}

	p.yearnTokenVault.Merge(swapInfo.yearnTokenVaultModified)
}

// CanSwapFrom only allows wBLT swap to other tokens or other tokens to wBLT
func (p *PoolSimulator) CanSwapFrom(address string) []string {
	return p.CanSwapTo(address)
}

// CanSwapTo only allows wBLT swap to other tokens or other tokens to wBLT
func (p *PoolSimulator) CanSwapTo(address string) []string {
	if !strings.EqualFold(address, p.yearnTokenVault.Address) {
		return []string{p.yearnTokenVault.Address}
	}

	whitelistedTokens := p.vault.WhitelistedTokens
	swappableTokens := make([]string, 0, len(whitelistedTokens)-1)
	for _, token := range whitelistedTokens {
		tokenAddress := token

		if address == tokenAddress {
			continue
		}

		swappableTokens = append(swappableTokens, tokenAddress)
	}

	return swappableTokens
}

func (p *PoolSimulator) GetMetaInfo(tokenIn string, tokenOut string) any {
	var directionFlag uint8 = 0

	if strings.EqualFold(tokenIn, p.yearnTokenVault.Address) {
		directionFlag = 1
	}
	return Meta{
		GlpManager:      p.glpManager.Address,
		StakeGLP:        p.glpManager.StakeGlp,
		YearnVault:      p.yearnTokenVault.Address,
		DirectionFlag:   directionFlag,
		ApprovalAddress: p.glpManager.Address,
		BlockNumber:     p.Info.BlockNumber,
	}
}

func (p *PoolSimulator) AfterMsgpackUnmarshal() error {
	if p.vaultUtils != nil {
		p.vaultUtils.vault = p.vault
	}
	return nil
}
