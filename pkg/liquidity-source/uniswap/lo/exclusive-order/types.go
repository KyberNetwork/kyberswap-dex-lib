package uniswaplo

import (
	ethrpcabi "github.com/KyberNetwork/ethrpc/abi"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

type OrderInfo struct {
	Reactor                      common.Address
	Swapper                      common.Address
	Nonce                        *uint256.Int
	Deadline                     *uint256.Int
	AdditionalValidationContract common.Address
	AdditionalValidationData     []uint8
}

type DutchOutput struct {
	Token       common.Address
	StartAmount *uint256.Int
	EndAmount   *uint256.Int
	Recipient   common.Address
}

type ExclusiveDutchOrder struct {
	Info                   OrderInfo
	DecayStartTime         *uint256.Int
	DecayEndTime           *uint256.Int
	ExclusiveFiller        common.Address
	ExclusivityOverrideBps *uint256.Int
	InputToken             common.Address
	InputStartAmount       *uint256.Int
	InputEndAmount         *uint256.Int
	Outputs                []DutchOutput
}

// orderTuple
// reference: https://github.com/Uniswap/UniswapX/blob/e451175f285cfc7e11ae253b3b88b87e08cd1d91/src/lib/ExclusiveDutchOrderLib.sol#L8
var orderTuple, _ = abi.NewType("tuple", "", []abi.ArgumentMarshaling{
	{Name: "info", Type: "tuple", Components: []abi.ArgumentMarshaling{
		{Name: "reactor", Type: "address"},
		{Name: "swapper", Type: "address"},
		{Name: "nonce", Type: "uint256"},
		{Name: "deadline", Type: "uint256"},
		{Name: "additionalValidationContract", Type: "address"},
		{Name: "additionalValidationData", Type: "bytes"}},
	},
	{Name: "decayStartTime", Type: "uint256"},
	{Name: "decayEndTime", Type: "uint256"},
	{Name: "exclusiveFiller", Type: "address"},
	{Name: "exclusivityOverrideBps", Type: "uint256"},
	{Name: "inputToken", Type: "address"},
	{Name: "inputStartAmount", Type: "uint256"},
	{Name: "inputEndAmount", Type: "uint256"},
	{Name: "outputs", Type: "tuple[]", Components: []abi.ArgumentMarshaling{
		{Name: "token", Type: "address"},
		{Name: "startAmount", Type: "uint256"},
		{Name: "endAmount", Type: "uint256"},
		{Name: "recipient", Type: "address"},
	}},
})

var orderArguments = abi.Arguments{{Type: orderTuple}}

func DecodeOrder(order []byte) (ExclusiveDutchOrder, error) {
	input := struct {
		Order ExclusiveDutchOrder
	}{}
	if err := ethrpcabi.UnpackArgs(orderArguments, &input, order); err != nil {
		return ExclusiveDutchOrder{}, err
	}
	return input.Order, nil
}
