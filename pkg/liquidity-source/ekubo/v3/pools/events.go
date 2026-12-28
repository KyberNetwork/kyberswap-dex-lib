package pools

import (
	"bytes"
	"encoding/binary"
	"fmt"

	ethrpcabi "github.com/KyberNetwork/ethrpc/abi"
	"github.com/ethereum/go-ethereum/common"

	"github.com/KyberNetwork/int256"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ekubo/v3/abis"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ekubo/v3/math"
)

const (
	EventSwapped Event = iota + 1
	EventPositionUpdated
	EventVirtualOrdersExecuted
	EventOrderUpdated
	EventFeesDonated
	EventPoolBoosted
	EventVoteWeightApplied
)

type (
	Event int

	swappedEvent struct {
		sqrtRatioAfter *uint256.Int
		tickAfter      int32
		liquidityAfter *uint256.Int
	}
	positionUpdatedEvent struct {
		liquidityDelta *int256.Int
		lower          int32
		upper          int32
	}
)

func parseSwappedEventIfMatching(data []byte, poolKey IPoolKey) (*swappedEvent, error) {
	if len(data) < 116 {
		return nil, nil
	}

	poolId := data[20:52]
	expectedPoolId, err := poolKey.NumId()
	if err != nil {
		return nil, fmt.Errorf("computing expected pool id: %w", err)
	}
	if !bytes.Equal(poolId, expectedPoolId) {
		return nil, nil
	}

	return &swappedEvent{
		sqrtRatioAfter: math.FloatSqrtRatioToFixed(new(uint256.Int).SetBytes(data[84:96])),
		tickAfter:      int32(binary.BigEndian.Uint32(data[96:100])),
		liquidityAfter: new(uint256.Int).SetBytes(data[100:116]),
	}, nil
}

func parsePositionUpdatedEventIfMatching(data []byte, poolKey IPoolKey) (*positionUpdatedEvent, error) {
	values, err := UnpackPositionUpdated(data)
	if err != nil {
		return nil, err
	}

	expectedPoolId, err := poolKey.NumId()
	if err != nil {
		return nil, fmt.Errorf("computing expected pool id: %w", err)
	}

	if !bytes.Equal(expectedPoolId, values.PoolId[:]) {
		return nil, nil
	}

	if values.LiquidityDelta.IsZero() {
		return nil, nil
	}

	params := values.PositionId

	return &positionUpdatedEvent{
		liquidityDelta: values.LiquidityDelta,
		lower:          int32(binary.BigEndian.Uint32(params[24:28])),
		upper:          int32(binary.BigEndian.Uint32(params[28:32])),
	}, nil
}

// PositionUpdated is the data of a Core PositionUpdated event.
type PositionUpdated struct {
	Locker         common.Address
	PoolId         [32]byte
	PositionId     [32]byte
	LiquidityDelta *int256.Int
	BalanceUpdate  [32]byte
	StateAfter     [32]byte
}

// UnpackPositionUpdated decodes the data of a Core PositionUpdated event.
func UnpackPositionUpdated(data []byte) (*PositionUpdated, error) {
	var values PositionUpdated
	if err := ethrpcabi.UnpackArgs(abis.PositionUpdatedEvent.Inputs, &values, data); err != nil {
		return nil, fmt.Errorf("unpacking event data: %w", err)
	}
	return &values, nil
}
