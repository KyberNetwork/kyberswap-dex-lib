package uscoreprop

import (
	"bytes"
	"context"
	"errors"
	"slices"

	"github.com/KyberNetwork/ethrpc"
	kabi "github.com/KyberNetwork/ethrpc/abi"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ladder"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/eth"
)

// snapshot mirrors USCoreSampler.Snapshot field for field, so the unpacked tuple converts into it.
type snapshot struct {
	BlockNumber  *uint256.Int
	Timestamp    *uint256.Int
	ReserveQuote *uint256.Int
	ReserveBase  *uint256.Int
	Points0      []*uint256.Int
	Outs0        []*uint256.Int
	Status0      uint8
	Points1      []*uint256.Int
	Outs1        []*uint256.Int
	Status1      uint8
	Rounds       uint8
}

var (
	samplerABI      = lo.Must(abi.JSON(bytes.NewReader(samplerABIJson)))
	samplerBytecode = common.FromHex(samplerBytecodeHex)
	// sampleBps is the seed grid in bps of the basis, ladder.BuildSamplePointsNU256's for SampleSize.
	sampleBps = ladder.BuildSamplePointsNU256(uint256.NewInt(10000), ladder.SampleSize)
)

// sample runs USCoreSampler in one to-less eth_call: seed probes, grid and refinement rounds
// all happen on-chain at one block.
func sample(ctx context.Context, client *ethrpc.Client, pool common.Address, tokens [2]common.Address,
	units [2]*uint256.Int, overrides stateOverrides) (*snapshot, error) {
	args, err := kabi.Pack(&samplerABI, "", pool, tokens, units, sampleBps,
		uint256.NewInt(maxSamplePoints), uint256.NewInt(maxRefinementRounds))
	if err != nil {
		return nil, err
	}
	initCode := slices.Concat(samplerBytecode, args)
	data, err := eth.DeploylessCallWithGas(ctx, client.GetETHClient().Client(), initCode, samplerGas, overrides, nil)
	if isBareRevert(err) {
		// The public HyperEVM RPC sporadically (~5% of calls) reverts the sampler without data, and
		// the same call succeeds right after; retry once rather than skip the refresh.
		data, err = eth.DeploylessCallWithGas(ctx, client.GetETHClient().Client(), initCode, samplerGas, overrides, nil)
	}
	if err != nil {
		return nil, err
	}
	return decodeSnapshot(data)
}

func decodeSnapshot(data []byte) (*snapshot, error) {
	sampleErr := samplerABI.Errors["Sample"]
	if len(data) < 4 || !bytes.Equal(data[:4], sampleErr.ID[:4]) {
		return nil, ErrUnexpectedSamplerRevert
	}
	// A single tuple argument unpacks into the first field of the destination struct.
	var out struct{ Snapshot snapshot }
	if err := kabi.UnpackArgs(sampleErr.Inputs, &out, data[4:]); err != nil {
		return nil, err
	}
	return &out.Snapshot, nil
}

// isBareRevert reports an execution revert that carries no data.
func isBareRevert(err error) bool {
	var rpcErr rpc.Error
	var dataErr rpc.DataError
	return errors.As(err, &rpcErr) && rpcErr.ErrorCode() == 3 && (!errors.As(err, &dataErr) || dataErr.ErrorData() == nil)
}
