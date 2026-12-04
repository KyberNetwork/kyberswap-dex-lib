package unipoolv3

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/ethereum/go-ethereum/rpc"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/tracker"
)

// batchCaller is what the state reader needs of a node client: go-ethereum's rpc.Client has it.
type batchCaller interface {
	BatchCallContext(ctx context.Context, b []rpc.BatchElem) error
}

// batchRPC serves the state reader's JSON-RPC calls through a go-ethereum client, maxBatchCalls per batch. Each
// call keeps its own answer or error; a transport error fails the whole read.
type batchRPC struct {
	client batchCaller
}

func (b batchRPC) BatchCall(ctx context.Context, calls []tracker.Call) error {
	for start := 0; start < len(calls); start += maxBatchCalls {
		chunk := calls[start:min(start+maxBatchCalls, len(calls))]
		results := make([]json.RawMessage, len(chunk))
		elems := make([]rpc.BatchElem, len(chunk))
		for i := range chunk {
			elems[i] = rpc.BatchElem{Method: chunk[i].Method, Args: chunk[i].Params, Result: &results[i]}
		}
		if err := b.client.BatchCallContext(ctx, elems); err != nil {
			return err
		}
		for i := range chunk {
			chunk[i].Result, chunk[i].Err = results[i], callError(chunk[i].Method, elems[i].Error)
		}
	}
	return nil
}

// callError is a call's error as the state reader takes it: the error object a node answered for the call becomes a
// *tracker.RPCError, as the reader's own HTTP client returns it (the reader splits an eth_getLogs span the node
// refuses on one); any other error (no answer to the call, an undecodable result) is kept as it is.
func callError(method string, err error) error {
	var nodeErr rpc.Error
	if !errors.As(err, &nodeErr) {
		return err
	}
	out := &tracker.RPCError{Code: nodeErr.ErrorCode(), Message: nodeErr.Error()}
	var dataErr rpc.DataError
	if errors.As(err, &dataErr) && dataErr.ErrorData() != nil {
		if data, mErr := json.Marshal(dataErr.ErrorData()); mErr == nil {
			out.Data = data
		}
	}
	return fmt.Errorf("%s: %w", method, out)
}
