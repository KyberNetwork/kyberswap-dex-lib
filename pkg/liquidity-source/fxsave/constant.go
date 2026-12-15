package fxsave

import (
	"errors"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	DexType = valueobject.ExchangeFxSave

	// token order set by the lister
	idxFxUSD  = 0
	idxUSDC   = 1
	idxFxSave = 2

	// executeFxSave measured on a mainnet fork, gauge stake included
	gasDepositFxUSD = 445021
	gasDepositUSDC  = 438345
)

var (
	ErrInvalidToken  = errors.New("invalid token")
	ErrZeroAmount    = errors.New("zero amount")
	ErrNoState       = errors.New("pool state not tracked yet")
	ErrDepositClosed = errors.New("fxBASE deposit closed: stable token depegged or price expired")
	ErrOverflow      = errors.New("overflow")
)
