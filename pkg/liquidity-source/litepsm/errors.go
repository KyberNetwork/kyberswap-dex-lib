package litepsm

import "errors"

var (
	ErrSellGemHalted          = errors.New("DssLitePsm/sell-gem-halted")
	ErrBuyGemHalted           = errors.New("DssLitePsm/buy-gem-halted")
	ErrOverflow               = errors.New("overflow")
	ErrInsufficientDAIBalance = errors.New("insufficient dai balance")
	ErrInsufficientGemBalance = errors.New("insufficient gem balance")
	ErrInvalidToken           = errors.New("invalid token")
	ErrVatNotLive             = errors.New("Vat/not-live")
	ErrVatIlkNotInit          = errors.New("Vat/ilk-not-init")
	ErrVatCeilingExceeded     = errors.New("Vat/ceiling-exceeded")
	ErrVatNotSafe             = errors.New("Vat/not-safe")
	ErrVatDust                = errors.New("Vat/dust")
)
