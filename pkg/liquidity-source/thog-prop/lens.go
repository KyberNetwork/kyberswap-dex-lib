package thogprop

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"

	ethrpcabi "github.com/KyberNetwork/ethrpc/abi"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/eth"
)

var (
	snapshotLensABI    = mustLensABI()
	snapshotLensCode   = common.FromHex(strings.TrimSpace(snapshotLensBytecodeHex))
	snapshotLensResult = lensResultArguments()
)

func mustLensABI() abi.ABI {
	a, err := abi.JSON(bytes.NewReader(snapshotLensABIBytes))
	if err != nil {
		panic(err)
	}
	return a
}

func lensResultArguments() abi.Arguments {
	var args abi.Arguments
	for _, arg := range [][2]string{{"tag", "bytes4"}, {"block", "uint256"}, {"timestamp", "uint256"}, {"page", "bytes"},
		{"tokens", "address[]"}, {"amounts", "uint256[]"}, {"multipliers", "uint256[]"}} {
		t, err := abi.NewType(arg[1], "", nil)
		if err != nil {
			panic(err)
		}
		args = append(args, abi.Argument{Name: arg[0], Type: t})
	}
	return args
}

// lensInitCode is the lens creation code with its constructor argument (the proxy).
func lensInitCode(proxy common.Address) ([]byte, error) {
	args, err := snapshotLensABI.Pack("", proxy)
	if err != nil {
		return nil, err
	}
	return slices.Concat(snapshotLensCode, args), nil
}

func readSnapshotLens(ctx context.Context, client *rpc.Client, proxy common.Address, initCode []byte) (State, uint64, error) {
	gasPrice := (*hexutil.Big)(big.NewInt(1))
	data, err := eth.DeploylessCallWithGasPrice(ctx, client, initCode, snapshotLensGas, gasPrice, nil, nil)
	if err != nil {
		return State{}, 0, err
	}
	return decodeSnapshotLens(data, proxy)
}

func decodeSnapshotLens(data []byte, proxy common.Address) (State, uint64, error) {
	failed := snapshotLensABI.Errors["ReadFailed"]
	if len(data) >= 4 && bytes.Equal(data[:4], failed.ID[:4]) {
		values, err := failed.Inputs.Unpack(data[4:])
		if err != nil {
			return State{}, 0, refreshFailure("validation", "lens failure payload", err)
		}
		target := values[0].(common.Address)
		kind := "issuer"
		if target == proxy {
			kind = "contract"
		}
		return State{}, 0, refreshFailure(kind, "lens read", fmt.Errorf("target %s selector %x: 0x%x", target, values[1].([4]byte), values[2].([]byte)))
	}
	var out struct {
		Tag                  [4]byte
		Block, Timestamp     *uint256.Int
		Page                 []byte
		Tokens               []common.Address
		Amounts, Multipliers []*uint256.Int
	}
	if err := ethrpcabi.UnpackArgs(snapshotLensResult, &out, data); err != nil {
		return State{}, 0, refreshFailure("validation", "lens result", err)
	}
	if out.Tag != [4]byte{'T', 'H', 'G', '8'} {
		return State{}, 0, refreshFailure("validation", "lens tag", ErrInvalidState)
	}
	block, timestamp := out.Block, out.Timestamp
	if !block.IsUint64() || !timestamp.IsUint64() || timestamp.IsZero() {
		return State{}, 0, refreshFailure("validation", "lens context", ErrInvalidState)
	}
	page, err := decodeSnapshot(out.Page)
	if err != nil {
		return State{}, 0, refreshFailure("validation", "lens page", err)
	}
	if page.BlockNumber == nil || !page.BlockNumber.Eq(block) {
		return State{}, 0, refreshFailure("validation", "lens block", ErrInvalidState)
	}
	tokens, amounts, multipliers := out.Tokens, out.Amounts, out.Multipliers
	if len(tokens) != len(amounts) || len(tokens) != len(multipliers) || len(tokens) > maxTokens {
		return State{}, 0, refreshFailure("validation", "lens share tokens", ErrInvalidState)
	}
	// The lens lists only tokens with a nonzero stored multiplier.
	shares := make(map[string]ShareBalance, len(tokens))
	for i, token := range tokens {
		key := hexutil.Encode(token[:])
		if _, exists := shares[key]; exists || multipliers[i].IsZero() {
			return State{}, 0, refreshFailure("validation", "lens share tokens", ErrInvalidState)
		}
		shares[key] = ShareBalance{Shares: *amounts[i], Multiplier: *multipliers[i]}
	}
	state, err := snapshotState(page, shares)
	if err != nil {
		return State{}, 0, refreshFailure("validation", "lens snapshot", err)
	}
	return state, timestamp.Uint64(), nil
}

// Only a provider capability/gas rejection selects the Multicall3 reader.
// Contract/issuer errors and malformed payloads remain explicit refresh failures.
func lensUnsupported(err error) bool {
	var readFailure *refreshError
	if errors.As(err, &readFailure) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	message := strings.ToLower(err.Error())
	if strings.Contains(message, "gas") && (strings.Contains(message, "out of gas") || strings.Contains(message, "exceed") || strings.Contains(message, "limit") || strings.Contains(message, "allowance")) {
		return true
	}
	return strings.Contains(message, "creat") && (strings.Contains(message, "unsupported") || strings.Contains(message, "not supported") || strings.Contains(message, "not allowed") || strings.Contains(message, "disabled"))
}
